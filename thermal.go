package main

import (
	"fmt"
	"time"
)

type thermalReading struct {
	CPU, GPU int // 摄氏度，0 表示无数据
}

func (r thermalReading) label() string {
	switch {
	case r.CPU == 0 && r.GPU == 0:
		return ""
	case r.CPU == 0:
		return fmt.Sprintf("GPU %d°C", r.GPU)
	case r.GPU == 0:
		return fmt.Sprintf("CPU %d°C", r.CPU)
	default:
		return fmt.Sprintf("CPU %d°C  GPU %d°C", r.CPU, r.GPU)
	}
}

// defaultTemperatureEnabled 是新建配置和新曲线的温控开关默认值；用户保存过的开关仍优先。
const defaultTemperatureEnabled = true

// alwaysUseTemperature 可在编译期强制始终使用温度曲线（目前为关闭）。
const alwaysUseTemperature = false

type thermalPolicy struct {
	curvePolicy
}

func (p *thermalPolicy) next(cur int, r thermalReading, now time.Time) int {
	return p.nextCurve(cur, r.CPU, r.GPU, 0, now, DefaultFanCurve())
}

// TemperatureLabel 汇总当前显示用温度；温度不再依赖连接或自动模式。
func (c *Controller) TemperatureLabel() string {
	c.mu.Lock()
	temp := c.temps
	c.mu.Unlock()
	if temp.CPU == 0 && temp.GPU == 0 {
		return fmt.Sprintf("CPU %d%%", cpuLoad())
	}
	if temp.CPU == 0 {
		return fmt.Sprintf("CPU %d%%  GPU %d°C", cpuLoad(), temp.GPU)
	}
	return temp.label()
}

func (c *Controller) resetFanPolicyLocked() {
	c.auto = autoGear{}
}

// 调用者持有 setMu。只在用户由手动切回自动时读取新样本并立即定位温区。
func (c *Controller) resumeAutoLocked(lk link, read func() (int, int)) error {
	if !c.syncDeviceLocked(lk) {
		return fmt.Errorf("未确认设备档位，保持手动")
	}
	c.mu.Lock()
	cur, curve := c.settings.Speed, c.curve
	c.mu.Unlock()
	var auto autoGear
	if curve.Enabled && read != nil {
		auto.temp.CPU, auto.temp.GPU = read()
	}
	want := auto.policy.resumeGear(cur, auto.temp.CPU, auto.temp.GPU, cpuLoad(), time.Now(), curve)
	if want != cur && !c.syncDeviceLocked(lk) {
		return fmt.Errorf("档位尚未稳定，保持手动")
	}
	c.mu.Lock()
	if c.lk != lk || c.settings.Speed != cur || c.curve != curve {
		c.mu.Unlock()
		return fmt.Errorf("档位或曲线已变化，取消本次自动调速")
	}
	if want != cur {
		f := c.baseFrame
		f[5+offFanMode] = c.cfg.FanModeFixed
		f[5+offSpeed] = byte(c.cfg.Speeds[want])
		c.mu.Unlock()
		if err := c.writeConfig(lk, f, fmt.Sprintf("恢复自动 %d → %d", cur, want)); err != nil {
			return err
		}
		c.mu.Lock()
		if c.lk != lk {
			c.mu.Unlock()
			return errLinkClosed
		}
	}
	defer c.mu.Unlock()
	c.settings.FanAI, c.settings.Speed = true, want
	c.auto = auto
	return c.persistLocked()
}
