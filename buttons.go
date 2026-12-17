package main

import (
	"errors"
	"fmt"
	"time"
)

// 05/0F 的 data[13] 表示当前档位。1A/06 只回转速，06/0F 是写入回显。
// 硬件没有报告按键来源。自动模式下单独采样档位，不加快温控决策。
const (
	f9ButtonPoll    = 250 * time.Millisecond
	f9ButtonConfirm = 60 * time.Millisecond
	f9Settle        = 1200 * time.Millisecond
	f9Confirm       = 180 * time.Millisecond
)

var errMovingGear = errors.New("设备配置仍在变化，暂缓调速")
var errButtonSequence = errors.New("连续两次读到外部换档")

// 返回等价的设置帧模板，始终保存完整的灯光和厂商字段，不发写指令。
func (c *Controller) readDeviceConfig(lk link) (Frame, error) {
	b, err := c.configRequest(lk, LightRead(), "核对设备档位 05/0f")
	if err != nil {
		return Frame{}, err
	}
	lc, ok := ParseLightConfig(b[:])
	if off := c.cfg.BrightnessOffset; off >= 0 && off < setDataLen {
		lc.Brightness = b[5+off]
	}
	if !ok || indexOf(c.cfg.Speeds, lc.Speed) < 0 ||
		indexOf(c.cfg.LightModes, lc.LightMode) < 0 ||
		lc.Brightness > 9 || (lc.FanMode != c.cfg.FanModeFixed && lc.FanMode != c.cfg.FanModeAI) || lc.Multi > 1 {
		return Frame{}, errors.New("F9 读回的配置无效，暂缓调速")
	}
	return NewFrame(cmdSet, subSet, 0, b[5:]), nil
}

// 只有两份相同的回复才能成为写入模板。连按时可以先确认手动意图，
// 即使最终绕回了原档，也不能让下一轮自动策略重新接管。
func (c *Controller) stableDeviceConfig(lk link, done <-chan struct{}, baseline Frame) (Frame, error) {
	f, err := c.readDeviceConfig(lk)
	if err != nil || f == baseline {
		return f, err
	}
	// 刚写入时固件读回值可能尚未更新。第二次确认等到稳定期结束。
	const speed = 5 + offSpeed
	gearChange := baseline[0] != 0 && f[speed] != baseline[speed]
	delay := f9Confirm
	if gearChange {
		delay = f9ButtonConfirm
	}
	c.mu.Lock()
	delay = max(delay, f9Settle-time.Since(c.lastWrite))
	c.mu.Unlock()
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-done:
		return Frame{}, errLinkClosed
	case <-timer.C:
	}
	second, err := c.readDeviceConfig(lk)
	if err != nil {
		return Frame{}, err
	}
	if second != f {
		if gearChange && second[speed] != baseline[speed] {
			return Frame{}, fmt.Errorf("%w（原档 %d，读到 %d、%d）", errButtonSequence, baseline[speed], f[speed], second[speed])
		}
		if gearChange {
			c.mu.Lock()
			c.addLog("SYS", "", fmt.Sprintf("仅一次读到档位 %d，复查为 %d，本轮不调速", f[speed], second[speed]))
			c.mu.Unlock()
		}
		return Frame{}, errMovingGear
	}
	return second, nil
}

// 调用者持有 c.mu。连按中尚未确定最终档位时只保存手动模式，不回写设备。
func (c *Controller) followButtonLocked(note string) {
	c.settings.FanAI = false
	c.resetFanPolicyLocked()
	c.lastSet = Frame{}
	c.followUntil = time.Now().Add(2 * time.Second)
	c.addLog("SYS", "", note)
	_ = c.persistLocked()
}

// 调用者持有 c.mu。重连时也只读设备配置，禁止用旧手动档位覆盖断开期间的操作。
func (c *Controller) adoptDeviceLocked(f Frame) {
	d := f[5:]
	old := c.baseFrame
	ownWrite := f == c.pendingSet
	c.pendingSet = Frame{}
	c.baseFrame = f
	gear := indexOf(c.cfg.Speeds, d[offSpeed])
	c.settings.Speed = gear
	c.settings.LightMode = indexOf(c.cfg.LightModes, d[offLightMode])
	off := c.cfg.BrightnessOffset
	if off < 0 || off >= setDataLen {
		off = offBrightness
	}
	c.settings.Brightness = int(d[off])
	color := fmt.Sprintf("#%02x%02x%02x", d[offR], d[offG], d[offB])
	if len(c.settings.Colors) == 0 {
		c.settings.Colors, c.settings.ColorSel = []string{color}, 0
	} else {
		c.settings.Colors = append([]string(nil), c.settings.Colors...)
		c.settings.Colors[c.settings.ColorSel] = color
	}
	if f != c.lastSet {
		c.lastSet = Frame{}
	}
	if ownWrite {
		c.addLog("SYS", "", "重连已核实上次写入")
	}
	if !ownWrite && old[0] != 0 && old[5+offSpeed] != d[offSpeed] {
		c.followButtonLocked(fmt.Sprintf("设备档位 %d → %d，已确认两次，跟随手动", old[5+offSpeed], d[offSpeed]))
	} else if old[0] != 0 && !c.settings.FanAI {
		_ = c.persistLocked()
	}
}

func (c *Controller) persistLocked() error {
	p := c.settings
	if c.statePath == "" || settingsEqual(p, c.lastSaved) {
		return nil
	}
	if err := SaveSettings(c.statePath, p); err != nil {
		c.addLog("ERR", "", "保存设置失败："+err.Error())
		return err
	}
	c.lastSaved = p
	return nil
}

// 自动模式和连按期间额外读取档位。手动稳定后或读取失败时回到慢速轮询。
func (c *Controller) pollButtons(lk link) {
	c.setMu.Lock()
	defer c.setMu.Unlock()
	c.mu.Lock()
	check := c.lk == lk && c.configFails == 0 && (c.settings.FanAI || time.Now().Before(c.followUntil))
	c.mu.Unlock()
	if check {
		c.syncDeviceLocked(lk)
	}
}

// 调用者持有 setMu 直至本轮自动调速结束，避免 UI 设置和设备采样交错。
func (c *Controller) syncDeviceLocked(lk link) bool {
	c.mu.Lock()
	if c.lk != lk || lk == nil {
		c.mu.Unlock()
		return false
	}
	done, base := c.stopCh, c.baseFrame
	c.mu.Unlock()
	f, err := c.stableDeviceConfig(lk, done, base)
	c.mu.Lock()
	if c.lk != lk || c.stopCh != done {
		c.mu.Unlock()
		return false
	}
	if err != nil {
		if errors.Is(err, errButtonSequence) {
			c.configFails = 0
			c.followButtonLocked(err.Error() + "，跟随手动，等待读回最终档位")
			c.mu.Unlock()
			return false
		}
		if errors.Is(err, errMovingGear) {
			c.configFails = 0
			c.mu.Unlock()
			return false
		}
		c.configFails++
		failures := c.configFails
		if failures == 1 {
			c.addLog("ERR", "", "无法核对设备档位，暂停自动写入："+err.Error())
		}
		c.mu.Unlock()
		if failures >= 3 || errors.Is(err, errLinkClosed) {
			c.dropLink(lk, err.Error())
		}
		return false
	}
	c.configFails = 0
	if c.setFails == 0 {
		c.lastErr = ""
	}
	// 超时的写入只能用重连后的第一次稳定读回核实。若设备仍是原档，
	// 也要清掉待核实记录，避免之后误认恰好切到目标档位的实体按键。
	if f != base || c.pendingSet[0] != 0 {
		c.adoptDeviceLocked(f)
	}
	c.mu.Unlock()
	return true
}
