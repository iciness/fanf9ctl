package main

import (
	"testing"
	"time"
)

func TestLowNoiseNoHunting(t *testing.T) {
	var policy thermalPolicy
	now := time.Unix(100000, 0)
	gear := 1
	changes := 0
	for i := 0; i < 2300; i++ {
		c := []int{50, 51, 52, 51, 54, 52}[i%6]
		if i%97 == 0 {
			c = 72
		}
		n := policy.next(gear, thermalReading{CPU: c, GPU: 42}, now)
		if n != gear {
			changes++
		}
		gear = n
		now = now.Add(2 * time.Second)
	}
	if changes != 1 || gear != 0 {
		t.Errorf("changes=%d gear=%d", changes, gear)
	}
}

func TestThermalEmergency(t *testing.T) {
	start := time.Unix(1000, 0)
	for _, r := range []thermalReading{{CPU: 90, GPU: 40}, {GPU: 82, CPU: 52}} {
		var p thermalPolicy
		if p.next(0, r, start) != 0 || p.next(0, r, start.Add(2*time.Second)) != 3 {
			t.Errorf("unexpected emergency timing for %+v", r)
		}
	}
}

func TestCoolingTiming(t *testing.T) {
	var p thermalPolicy
	now := time.Unix(9999, 0)
	gear := 3
	for i := 0; i < 210; i += 2 {
		gear = p.next(gear, thermalReading{CPU: 49, GPU: 41}, now.Add(time.Duration(i)*time.Second))
		if i < 45 && gear != 3 || i < 105 && gear < 2 || i < 195 && gear < 1 {
			t.Fatalf("premature drop %d s gear=%d", i, gear)
		}
	}
	if gear != 0 {
		t.Fatalf("idle gear=%d", gear)
	}
}

func TestGPUOnlyRise(t *testing.T) {
	var p thermalPolicy
	now := time.Unix(50000, 0)
	gear := 0
	for i := 0; i < 8; i++ {
		gear = p.next(gear, thermalReading{CPU: 50, GPU: 72}, now.Add(time.Duration(i)*2*time.Second))
	}
	if gear != 2 {
		t.Fatal(gear)
	}
}

func TestAlternatingTargetsStillRaiseGear(t *testing.T) {
	for _, tc := range []struct {
		name       string
		low, high  thermalReading
		want, wait int
	}{
		{"CPU", thermalReading{CPU: 75, GPU: 45}, thermalReading{CPU: 85, GPU: 45}, 2, 6},
		{"GPU", thermalReading{CPU: 50, GPU: 66}, thermalReading{CPU: 50, GPU: 76}, 2, 6},
		{"balanced", thermalReading{CPU: 63}, thermalReading{CPU: 79}, 1, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p thermalPolicy
			start := time.Unix(50000, 0)
			gear := 0
			for sec := 0; sec <= tc.wait+4; sec += 2 {
				r := tc.low
				if sec%4 == 2 {
					r = tc.high
				}
				gear = p.next(gear, r, start.Add(time.Duration(sec)*time.Second))
				if (sec < tc.wait && gear != 0) || (sec >= tc.wait && gear != tc.want) {
					t.Fatalf("at %ds got gear %d, want gear %d starting at %ds", sec, gear, tc.want, tc.wait)
				}
			}
		})
	}
}

func TestHigherGearNeedsItsOwnContinuousDemand(t *testing.T) {
	var p thermalPolicy
	start := time.Unix(50000, 0)
	gear := 0
	// 第 2 秒的 85°C 不计入后续升档时间。
	// 第 6 秒换到野兽档时，不打断新一轮超能档的计时。
	for i, sample := range []struct{ cpu, want int }{
		{75, 0}, {85, 0}, {75, 0}, {85, 2}, {85, 2}, {85, 3},
	} {
		gear = p.next(gear, thermalReading{CPU: sample.cpu}, start.Add(time.Duration(i)*2*time.Second))
		if gear != sample.want {
			t.Fatalf("at %ds got gear %d, want %d", i*2, gear, sample.want)
		}
	}
}

func TestAutoSourceChange(t *testing.T) {
	var a autoGear
	start := time.Unix(500, 0)
	gear := 1
	for i, sample := range []struct {
		cpu, gpu, load, want int
	}{
		{0, 0, 100, 1}, // 缺省负载策略需连续两拍确认
		{0, 0, 100, 2},
		{0, 0, 100, 2},
		{52, 45, 100, 2}, // 有温度时不再使用旧的升档请求
		{0, 0, 100, 2},   // 温度均缺失后重新累计负载样本
		{0, 0, 100, 3},
		{53, 45, 100, 3},
		{0, 0, 0, 3}, // 读取中断后不沿用以前的负载均值
		{0, 0, 0, 2},
		{92, 41, 0, 2}, // 数据恢复后，紧急升档从第一帧开始计时
		{92, 41, 0, 3},
	} {
		gear = a.next(gear, sample.load, thermalReading{sample.cpu, sample.gpu}, start.Add(time.Duration(i)*autoInterval))
		if gear != sample.want {
			t.Fatalf("sample %d gear=%d want=%d", i, gear, sample.want)
		}
	}
}

func TestThermalPause(t *testing.T) {
	var p thermalPolicy
	start := time.Unix(500, 0)
	for _, sec := range []int{0, 2, 4, 120} {
		if gear := p.next(0, thermalReading{CPU: 80}, start.Add(time.Duration(sec)*time.Second)); gear != 0 {
			t.Fatalf("stale readings after pause: gear=%d", gear)
		}
	}
}

func TestFanCurveHotSwap(t *testing.T) {
	dir := t.TempDir()
	c := &Controller{}
	c.initFanCurve(dir, true)
	v := c.GetFanCurve()
	if !v.Enabled {
		t.Fatal("existing useAfterburner setting not honored")
	}
	start := time.Unix(5000, 0)
	r := thermalReading{GPU: 85}
	if gear := c.auto.nextWithCurve(1, 50, r, start, v); gear != 3 {
		t.Fatal("GPU-only hard protection unavailable")
	}
	v.Enabled = false
	if err := c.SetFanCurve(v); err != nil {
		t.Fatal(err)
	}
	if c.auto.temp != (thermalReading{}) || !c.auto.policy.last.IsZero() {
		t.Fatal("stale sensor data after disabling temperature control")
	}
	c.initFanCurve(dir, true)
	v = c.GetFanCurve()
	if v.Enabled {
		t.Fatal("saved disabled flag must override useAfterburner")
	}
	if gear := c.auto.nextWithCurve(1, 50, r, start.Add(2*time.Second), v); gear != 1 {
		t.Fatal("disabled curve overrode existing CPU load policy")
	}
}
