package main

import (
	"testing"
	"time"
)

func TestResumeGear(t *testing.T) {
	v := DefaultFanCurve()
	v.Enabled = true
	custom := v
	custom.Bands[0].CPUUp = 60
	custom.Gears = [4]int{0, 2, 2, 2}
	custom.EmergencySec = 10
	off := v
	off.Enabled = false
	now := time.Unix(1000, 0)
	for _, tc := range []struct {
		name                      string
		curve                     FanCurve
		cur, cpu, gpu, load, want int
	}{
		{"boost to quiet", v, 3, 47, 37, 10, 0},
		{"CPU threshold", v, 0, 75, 40, 10, 2},
		{"GPU threshold", v, 0, 60, 76, 10, 3},
		{"CPU only", v, 3, 63, 0, 10, 1},
		{"custom boundary", custom, 3, 59, 40, 10, 0},
		{"custom mapping", custom, 0, 60, 40, 10, 2},
		{"CPU emergency", custom, 0, 90, 40, 10, 3},
		{"GPU emergency", custom, 1, 60, 82, 10, 3},
		{"GPU only low load", v, 3, 0, 40, 10, 1},
		{"GPU only medium load", v, 0, 0, 40, 35, 2},
		{"GPU only high load", v, 0, 0, 40, 70, 3},
		{"GPU only hot", v, 0, 0, 76, 10, 3},
		{"disabled", off, 1, 95, 85, 90, 1},
		{"no temperature", v, 3, 0, 0, 5, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 恢复自动只看本次样本，丢弃手动前的温度均值。
			p := curvePolicy{last: now.Add(-time.Second), cpuAvg: 81, gpuAvg: 71, loadAvg: 80}
			if got := p.resumeGear(tc.cur, tc.cpu, tc.gpu, tc.load, now, tc.curve); got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestResumeGearPreservesDelays(t *testing.T) {
	v := DefaultFanCurve()
	v.Enabled = true
	v.Bands[2].RiseSec, v.Bands[2].FallSec = 4, 6
	start := time.Unix(1000, 0)
	var p curvePolicy
	gear := p.resumeGear(3, 50, 40, 10, start, v)
	if gear != 0 {
		t.Fatalf("expected immediate quiet mode, got %d", gear)
	}
	// 第 2 秒开始升档计时，第 8 秒开始降档计时。
	for i, want := range []int{0, 0, 3, 3, 3, 3, 2} {
		sec := (i + 1) * 2
		cpu := 85
		if sec >= 8 {
			cpu = 20
		}
		gear = p.nextCurve(gear, cpu, 40, 10, start.Add(time.Duration(sec)*time.Second), v)
		if gear != want {
			t.Fatalf("at %ds got %d, want %d", sec, gear, want)
		}
	}
}
