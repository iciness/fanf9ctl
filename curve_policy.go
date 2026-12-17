package main

import (
	"math"
	"time"
)

// 状态按温区边界计时，输出始终是实际档位。档位重复时无需在相同转速间逐级等待。
type curvePolicy struct {
	last, fallSince, emergencySince time.Time
	riseSince                       [3]time.Time
	cpuAvg, gpuAvg, loadAvg         float64
}

func smoothTemp(prev float64, raw int, dt float64) float64 {
	avg := smoothAverage(prev, raw, dt)
	// 读数以整数摄氏度提供。均值逼近阈值时收敛到读数，避免一直差一点无法启动计时。
	if math.Abs(avg-float64(raw)) < 0.05 {
		return float64(raw)
	}
	return avg
}

func smoothAverage(prev float64, raw int, dt float64) float64 {
	if raw == 0 || prev == 0 || dt <= 0 {
		return float64(raw)
	}
	tau := 6.0
	if float64(raw) < prev {
		tau = 14
	}
	return prev + (float64(raw)-prev)*(1-math.Exp(-dt/tau))
}

// 条件中断就清空计时，设为 0 秒时首个满足条件的样本立即生效。
func heldSince(start *time.Time, now time.Time, active bool, seconds int) bool {
	if !active {
		*start = time.Time{}
		return false
	}
	if start.IsZero() {
		*start = now
	}
	return now.Sub(*start) >= time.Duration(seconds)*time.Second
}

// 只在用户从手动切回自动时调用。以基础档和新样本重新定位温区，
// 避免沿用手动档的降档回差。v 是值副本，下一拍仍按原曲线计时。
func (p *curvePolicy) resumeGear(cur, cpu, gpu, load int, now time.Time, v FanCurve) int {
	*p = curvePolicy{}
	if !v.Enabled || (cpu == 0 && gpu == 0) {
		return cur
	}
	for i := range v.Bands {
		v.Bands[i].RiseSec = 0
	}
	v.EmergencySec = 0
	return p.nextCurve(0, cpu, gpu, load, now, v)
}

func (p *curvePolicy) nextCurve(cur, cpu, gpu, load int, now time.Time, v FanCurve) int {
	cur = clamp(cur, 0, 3)
	dt := now.Sub(p.last).Seconds()
	if dt > 10 || dt <= 0 { // 唤醒、采样中断后重新计时
		*p = curvePolicy{}
	}
	p.last = now
	// 负载兜底按物理档位工作，不把负载等级当成用户温区索引。
	// 切换映射时重新计算普通档等待，GPU 紧急保护沿用已有连续样本。
	defaultGears := DefaultFanCurve().Gears
	if v.Gears != defaultGears && (cpu == 0) != (p.cpuAvg == 0) {
		p.riseSince = [3]time.Time{}
		p.fallSince = time.Time{}
	}
	p.cpuAvg = smoothTemp(p.cpuAvg, cpu, dt)
	p.gpuAvg = smoothTemp(p.gpuAvg, gpu, dt)
	p.loadAvg = smoothAverage(p.loadAvg, clamp(load, 1, 100), dt)

	// 最高保护直接看原始样本，不受用户设定的延时、温度平均或档位映射限制。
	hot := cpu >= v.EmergencyCPU || gpu >= v.EmergencyGPU
	urgent := heldSince(&p.emergencySince, now, hot, v.EmergencySec)
	if cpu >= 95 || gpu >= 85 || urgent || (cur == 3 && hot) {
		p.riseSince = [3]time.Time{}
		p.fallSince = time.Time{}
		return 3
	}

	// 缺少 CPU 温度时保留负载兜底，GPU 仍可请求升档。
	floor := 0
	if cpu == 0 {
		v.Gears = defaultGears
		floor = 1
		if p.loadAvg >= 35 {
			floor = 2
		}
		if p.loadAvg >= 70 {
			floor = 3
		}
	}
	if cur == 3 && v.Gears[3] < 3 {
		// 重连后也能根据设备实际档位识别超能覆盖。满足最高温区降档条件才解除。
		th := v.Bands[2]
		cool := p.cool(th, cpu, gpu, 3)
		if !heldSince(&p.fallSince, now, cool, th.FallSec) {
			return 3
		}
		p.fallSince = time.Time{}
		return v.Gears[3]
	}

	// 从手动切到自动、修改映射或重连时，当前档可能不在曲线上。
	// 映射范围内的空缺档保留实际转速，仅用上方温区定位升降边界。
	current := clamp(cur, v.Gears[0], v.Gears[3])
	band := 0
	for band < 3 && v.Gears[band] < current {
		band++
	}
	target := floor
	for i, th := range v.Bands {
		if p.cpuAvg >= float64(th.CPUUp) || p.gpuAvg >= float64(th.GPUUp) {
			target = max(target, i+1)
		}
	}
	// 持续高温允许绕过平滑，但仍需满足对应升档时间。
	mid, high := v.Bands[1], v.Bands[2]
	if cpu >= high.CPUUp || gpu >= high.GPUUp {
		target = 3
	} else if cpu >= mid.CPUUp+4 || gpu >= mid.GPUUp+4 {
		target = max(target, 2)
	}

	// 高一档的请求也计入低档计时。跨越更高阈值时保留已满足的低档时间。
	next := current
	for i, th := range v.Bands {
		active := i < target && v.Gears[i+1] > current
		ready := heldSince(&p.riseSince[i], now, active, th.RiseSec)
		if ready || (active && cpu == 0 && cur == 0 && i < floor) {
			next = v.Gears[i+1]
		}
	}
	if band > floor && v.Gears[target] <= current {
		th := v.Bands[band-1]
		if heldSince(&p.fallSince, now, p.cool(th, cpu, gpu, band), th.FallSec) {
			p.fallSince = time.Time{}
			return v.Gears[band-1]
		}
	} else {
		p.fallSince = time.Time{}
	}
	return next
}

func (p *curvePolicy) cool(th CurveBand, cpu, gpu, band int) bool {
	if cpu == 0 && p.loadAvg >= float64([3]int{0, 22, 55}[band-1]) {
		return false
	}
	return p.cpuAvg <= float64(th.CPUDown) && p.gpuAvg <= float64(th.GPUDown) &&
		cpu < th.CPUUp && gpu < th.GPUUp
}
