package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFanCurveValidation(t *testing.T) {
	v := DefaultFanCurve()
	v.Gears = [4]int{0, 0, 2, 2}
	v.Bands[0].CPUDown, v.Bands[0].GPUDown = 20, 20
	v.Bands[0].RiseSec, v.Bands[0].FallSec = 120, 600
	v.Bands[1].RiseSec, v.Bands[1].FallSec = 0, 0
	v.EmergencyCPU, v.EmergencyGPU, v.EmergencySec = 94, 84, 10
	if err := v.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*FanCurve)
	}{
		{"negative gear", func(x *FanCurve) { x.Gears[0] = -1 }},
		{"high gear", func(x *FanCurve) { x.Gears[3] = 4 }},
		{"decreasing gear", func(x *FanCurve) { x.Gears[2] = 3 }},
		{"low CPU", func(x *FanCurve) { x.Bands[0].CPUDown = 19 }},
		{"low GPU", func(x *FanCurve) { x.Bands[0].GPUDown = 19 }},
		{"CPU overlap", func(x *FanCurve) { x.Bands[0].CPUDown = x.Bands[0].CPUUp }},
		{"GPU overlap", func(x *FanCurve) { x.Bands[0].GPUDown = x.Bands[0].GPUUp }},
		{"CPU up order", func(x *FanCurve) { x.Bands[0].CPUUp = x.Bands[1].CPUUp }},
		{"CPU down order", func(x *FanCurve) { x.Bands[2].CPUDown = x.Bands[1].CPUDown }},
		{"GPU up order", func(x *FanCurve) { x.Bands[0].GPUUp = x.Bands[1].GPUUp }},
		{"GPU down order", func(x *FanCurve) { x.Bands[2].GPUDown = x.Bands[1].GPUDown }},
		{"negative rise", func(x *FanCurve) { x.Bands[0].RiseSec = -1 }},
		{"long rise", func(x *FanCurve) { x.Bands[0].RiseSec = 121 }},
		{"negative fall", func(x *FanCurve) { x.Bands[0].FallSec = -1 }},
		{"long fall", func(x *FanCurve) { x.Bands[0].FallSec = 601 }},
		{"emergency CPU", func(x *FanCurve) { x.EmergencyCPU = x.Bands[2].CPUUp }},
		{"emergency GPU", func(x *FanCurve) { x.EmergencyGPU = x.Bands[2].GPUUp }},
		{"high CPU", func(x *FanCurve) { x.EmergencyCPU = 95 }},
		{"high GPU", func(x *FanCurve) { x.EmergencyGPU = 85 }},
		{"negative emergency", func(x *FanCurve) { x.EmergencySec = -1 }},
		{"long emergency", func(x *FanCurve) { x.EmergencySec = 11 }},
	} {
		bad := v
		tc.change(&bad)
		if err := bad.Validate(); err == nil {
			t.Errorf("invalid curve accepted: %s", tc.name)
		}
	}
}

func TestFanCurveEmergencyOverride(t *testing.T) {
	v := DefaultFanCurve()
	v.Gears = [4]int{0, 0, 1, 2}
	v.EmergencyCPU, v.EmergencyGPU, v.EmergencySec = 93, 83, 10
	start := time.Unix(5000, 0)
	for _, r := range []thermalReading{{CPU: 95}, {CPU: 53, GPU: 85}, {GPU: 85}} {
		var p curvePolicy
		if got := p.nextCurve(0, r.CPU, r.GPU, 0, start, v); got != 3 {
			t.Errorf("hard limit failed for %+v: %d", r, got)
		}
	}
	for _, r := range []thermalReading{{CPU: 93}, {CPU: 53, GPU: 83}} {
		var p curvePolicy
		gear := 0
		for i := 0; i <= 16; i += 2 {
			cpu, gpu := r.CPU, r.GPU
			if i == 4 {
				cpu, gpu = 60, 42
			}
			gear = p.nextCurve(gear, cpu, gpu, 0, start.Add(time.Duration(i)*time.Second), v)
			if (gear == 3) != (i == 16) {
				t.Fatalf("emergency interrupted at 4s, got gear %d at %ds for %+v", gear, i, r)
			}
		}
	}
	v.EmergencySec = 0
	var p curvePolicy
	if p.nextCurve(1, v.EmergencyCPU, 40, 5, start, v) != 3 {
		t.Fatal("zero delay did not override the custom gear cap")
	}
	for i := 2; i < 90; i += 2 {
		gear := p.nextCurve(3, 50, 35, 5, start.Add(time.Duration(i)*time.Second), v)
		if gear != 3 {
			if gear != 2 || i < 45 {
				t.Fatalf("premature emergency release: gear %d at %ds", gear, i)
			}
			return
		}
	}
	t.Fatal("emergency override never released")
}

func TestFanCurveCustomThresholds(t *testing.T) {
	v := DefaultFanCurve()
	v.Bands[1] = CurveBand{82, 71, 69, 61, 0, 0}
	v.Bands[2] = CurveBand{88, 79, 79, 71, 0, 0}
	start := time.Unix(1000, 0)
	for _, tc := range []struct{ cpu, gpu, want int }{
		{85, 40, 1}, {86, 40, 2}, {88, 40, 3},
		{47, 74, 1}, {47, 75, 2}, {47, 79, 3},
	} {
		var p curvePolicy
		p.nextCurve(1, 50, 40, 0, start, v)
		if got := p.nextCurve(1, tc.cpu, tc.gpu, 0, start.Add(2*time.Second), v); got != tc.want {
			t.Errorf("custom raw threshold %+v produced %d", tc, got)
		}
	}
}

func TestFanCurveRepeatedGears(t *testing.T) {
	v := DefaultFanCurve()
	v.Gears = [4]int{0, 0, 2, 2}
	start := time.Unix(1000, 0)
	var p curvePolicy
	gear := 0
	for i := 0; i <= 10; i += 2 {
		gear = p.nextCurve(gear, 80, 45, 0, start.Add(time.Duration(i)*time.Second), v)
		if (i < 6 && gear != 0) || (i >= 6 && gear != 2) {
			t.Fatalf("omitted gear on rise: %d at %ds", gear, i)
		}
	}
	p = curvePolicy{}
	for i := 0; i <= 70; i += 2 {
		gear = p.nextCurve(gear, 55, 42, 0, start.Add(time.Duration(i)*time.Second), v)
		if (i < 60 && gear != 2) || (i >= 60 && gear != 0) {
			t.Fatalf("omitted gear on fall: %d at %ds", gear, i)
		}
	}
	v.Bands[1].FallSec = 0
	p = curvePolicy{}
	if got := p.nextCurve(1, 55, 42, 0, start, v); got != 0 {
		t.Fatalf("zero delay after manual mode returned %d", got)
	}
}

func TestFanCurveUnmappedManualGear(t *testing.T) {
	v := DefaultFanCurve()
	v.Gears = [4]int{0, 0, 2, 2}
	start := time.Unix(1000, 0)
	for _, tc := range []struct {
		name            string
		cpu, wait, want int
	}{
		{"cool", 50, v.Bands[1].FallSec, 0},
		{"hot", 80, v.Bands[1].RiseSec, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p curvePolicy
			gear := 1
			for sec := 0; sec <= tc.wait+2; sec += 2 {
				gear = p.nextCurve(gear, tc.cpu, 40, 0, start.Add(time.Duration(sec)*time.Second), v)
				if (sec < tc.wait && gear != 1) || (sec >= tc.wait && gear != tc.want) {
					t.Fatalf("at %ds got gear %d, expected 1 until %ds then %d", sec, gear, tc.wait, tc.want)
				}
			}
		})
	}
}

func TestFanCurveEmergencyReconnect(t *testing.T) {
	v := DefaultFanCurve()
	v.Gears = [4]int{0, 0, 2, 2}
	start := time.Unix(1000, 0)
	var p curvePolicy
	gear := p.nextCurve(1, 95, 40, 0, start, v)
	if gear != 3 {
		t.Fatal("hard protection did not engage")
	}
	// 重连保留设备读回的档位，但温控历史和计时都已清空。
	p = curvePolicy{}
	wait := v.Bands[2].FallSec
	for sec := 0; sec <= wait+2; sec += 2 {
		gear = p.nextCurve(gear, 50, 40, 0, start.Add(time.Minute+time.Duration(sec)*time.Second), v)
		if (sec < wait && gear != 3) || (sec >= wait && gear != 2) {
			t.Fatalf("at %ds after reconnect got gear %d, expected 3 until %ds then 2", sec, gear, wait)
		}
	}
}

func TestFanCurveSettlesOnExactThreshold(t *testing.T) {
	v := DefaultFanCurve()
	start := time.Unix(1000, 0)
	for _, tc := range []struct {
		name                            string
		initial, steady, from, to, wait int
	}{
		{"rise", 62, 63, 0, 1, v.Bands[0].RiseSec},
		{"fall", 67, 57, 1, 0, v.Bands[0].FallSec},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p curvePolicy
			gear := p.nextCurve(tc.from, tc.initial, 40, 0, start, v)
			for sec := 2; sec <= tc.wait+90; sec += 2 {
				gear = p.nextCurve(gear, tc.steady, 40, 0, start.Add(time.Duration(sec)*time.Second), v)
				if sec <= tc.wait && gear != tc.from {
					t.Fatalf("changed too early at %ds", sec)
				}
			}
			if gear != tc.to {
				t.Fatalf("stuck in gear %d at %d°C, average %.12f", gear, tc.steady, p.cpuAvg)
			}
		})
	}
}

func TestFanCurvePhysicalLoadFallback(t *testing.T) {
	start := time.Unix(1000, 0)
	for _, tc := range []struct {
		gears      [4]int
		load, want int
	}{
		{[4]int{0, 3, 3, 3}, 1, 1},
		{[4]int{0, 0, 0, 1}, 45, 2},
		{[4]int{0, 0, 0, 1}, 100, 3},
	} {
		v := DefaultFanCurve()
		v.Gears = tc.gears
		var p curvePolicy
		gear := 0
		for sec := 0; sec <= 120; sec += 2 {
			gear = p.nextCurve(gear, 0, 35, tc.load, start.Add(time.Duration(sec)*time.Second), v)
			if gear != tc.want {
				t.Fatalf("load %d%% on %v got gear %d at %ds, want %d", tc.load, tc.gears, gear, sec, tc.want)
			}
		}
	}
}

func TestFanCurveGPUAndSensorRecovery(t *testing.T) {
	v := DefaultFanCurve()
	v.Gears = [4]int{0, 0, 0, 1}
	v.Bands[1].GPUUp, v.Bands[1].RiseSec = 63, 2
	v.Bands[2].GPUUp, v.Bands[2].RiseSec = 73, 0
	start := time.Unix(1000, 0)
	var p curvePolicy
	gear := 0
	for i, r := range []struct{ cpu, gpu, want int }{
		{0, 63, 1}, // 使用物理负载兜底，仍须满足用户的 GPU 升档等待
		{0, 63, 2},
		{50, 63, 1}, // CPU 恢复，重新使用自定义映射
		{0, 73, 3},  // GPU 高温按自定义普通升档门槛和零秒等待生效
	} {
		gear = p.nextCurve(gear, r.cpu, r.gpu, 1, start.Add(time.Duration(i)*2*time.Second), v)
		if gear != r.want {
			t.Fatalf("sample %d got gear %d, want %d", i, gear, r.want)
		}
	}
}

func TestFanCurvePersistence(t *testing.T) {
	dir := t.TempDir()
	c := &Controller{settings: Settings{Speed: 2, FanAI: false}}
	c.initFanCurve(dir, true)
	v := c.GetFanCurve()
	if v != DefaultFanCurve() {
		t.Fatalf("unexpected defaults: %+v", v)
	}
	v.Enabled = true
	v.Gears = [4]int{0, 1, 1, 2}
	v.EmergencySec = 0
	if err := c.SetFanCurve(v); err != nil {
		t.Fatal(err)
	}
	v.EmergencySec = 9
	if err := c.SetFanCurve(v); err != nil {
		t.Fatal(err)
	}
	if c.settings.Speed != 2 || c.settings.FanAI {
		t.Fatal("curve edit changed manual mode")
	}
	bad := v
	bad.Gears[2] = -1
	if c.SetFanCurve(bad) == nil || c.GetFanCurve() != v {
		t.Fatal("invalid settings changed the active curve")
	}
	sim := &Controller{sim: true}
	sim.initFanCurve(dir, true)
	if sim.GetFanCurve() != DefaultFanCurve() {
		t.Fatal("simulation used the real curve")
	}
	mock := DefaultFanCurve()
	mock.Bands[0].RiseSec = 33
	if err := sim.SetFanCurve(mock); err != nil {
		t.Fatal(err)
	}
	real := &Controller{}
	real.initFanCurve(dir, false)
	if real.GetFanCurve() != v {
		t.Fatal("reloading did not preserve custom curve or enabled flag")
	}
	sim.initFanCurve(dir, false)
	if sim.GetFanCurve() != mock {
		t.Fatal("simulation failed to reload its own file")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 2 {
		t.Fatalf("expected two files and no leftover temp files, got %v, %v", files, err)
	}
	c.curvePath = filepath.Join(dir, "missing", "curve.json")
	if c.SetFanCurve(mock) == nil || c.GetFanCurve() != v {
		t.Fatal("file failure should leave active curve unchanged")
	}
}

func TestFanCurveMalformedFile(t *testing.T) {
	dir := t.TempDir()
	defaults := DefaultFanCurve()
	defaults.Enabled = true
	raw, _ := json.Marshal(defaults)
	for _, text := range []string{"{}", "{",
		strings.Replace(string(raw), "[0,1,2,3]", "[0,0,0]", 1),
		strings.Replace(string(raw), "[0,1,2,3]", "[0,1,2,3,3]", 1),
		strings.Replace(string(raw), "[0,1,2,3]", "[null,1,2,3]", 1),
		strings.Replace(string(raw), `"riseSec":12`, `"riseSec":null`, 1),
		strings.Replace(string(raw), `"emergencySec":2`, `"emergencySec":20`, 1),
	} {
		path := filepath.Join(dir, "curve.json")
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		var c Controller
		c.initFanCurve(dir, true)
		if c.GetFanCurve() != defaults || len(c.logs) != 1 {
			t.Errorf("malformed curve must fall back with warning: %s", text)
		}
	}
}

func TestTemperatureControlDefaults(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.UseAfterburner {
		t.Fatal("new config must enable temperature control")
	}
	if !DefaultFanCurve().Enabled {
		t.Fatal("default fan curve must enable temperature control")
	}
	c := &Controller{}
	c.initFanCurve(t.TempDir(), cfg.UseAfterburner)
	if !c.GetFanCurve().Enabled {
		t.Fatal("new controller must start with temperature control on")
	}
	// 没有曲线文件时，历史配置中显式保存的关闭仍然生效。
	off := &Controller{}
	off.initFanCurve(t.TempDir(), false)
	if off.GetFanCurve().Enabled {
		t.Fatal("explicit legacy disabled setting must be honored")
	}
	// 已经保存到 curve.json 的开关优先于初始默认值。
	dir := t.TempDir()
	saved := &Controller{}
	saved.initFanCurve(dir, true)
	v := saved.GetFanCurve()
	v.Enabled = false
	if err := saved.SetFanCurve(v); err != nil {
		t.Fatal(err)
	}
	reloaded := &Controller{}
	reloaded.initFanCurve(dir, true)
	if reloaded.GetFanCurve().Enabled {
		t.Fatal("saved disabled switch must survive reload")
	}
}
