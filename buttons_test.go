package main

import (
	"errors"
	"path/filepath"
	"testing"
)

// 仅对 06/0F 计数和注入写失败。可为若干次 05/0F 查询预排回复，
// 精确重现两次读档之间的按键，不依赖系统调度或真实蓝牙设备。
type buttonTestLink struct {
	*simLink
	samples     []Frame
	writes      int
	failNextSet bool
}

func (l *buttonTestLink) Write(b []byte) error {
	switch b[1] {
	case cmdRead:
		if len(l.samples) > 0 {
			l.push(l.samples[0][:])
			l.samples = l.samples[1:]
			return nil
		}
	case cmdSet:
		l.writes++
		if l.failNextSet {
			l.failNextSet = false
			return errors.New("write failed")
		}
	}
	return l.simLink.Write(b)
}

func newButtonTestController(t *testing.T, gear byte) (*Controller, *buttonTestLink) {
	t.Helper()
	lk := &buttonTestLink{simLink: newSimLink()}
	lk.pressGear(gear)
	c := &Controller{
		cfg: defaultConfig(), sim: true, lk: lk, stopCh: make(chan struct{}),
		curve: DefaultFanCurve(), settings: defaultSettings(),
	}
	c.settings.FanAI, c.settings.Speed, c.curve.Enabled = true, int(gear), true
	go c.readLoop(lk, c.stopCh)
	t.Cleanup(c.Disconnect)
	c.setMu.Lock()
	ok := c.syncDeviceLocked(lk)
	c.setMu.Unlock()
	if !ok || !c.settings.FanAI || c.settings.Speed != int(gear) || lk.writes != 0 {
		t.Fatal("initial read changed the gear or mode")
	}
	return c, lk
}

func TestButtonCycleBackToBoost(t *testing.T) {
	c, lk := newButtonTestController(t, 3)
	c.curve.Bands[2].FallSec = 0
	c.lastSet = c.buildFrame(c.settings)
	path := filepath.Join(t.TempDir(), "state.json")
	c.SetStatePath(path)

	// 超能 → 安静 → 平衡 → 野兽 → 超能。快采样读到两个不同的中间档，
	// 到下一次温控决策时，设备已经回到超能。
	lk.pressGear(0)
	lk.samples = []Frame{lk.config}
	lk.pressGear(1)
	c.pollButtons(lk)
	if c.settings.FanAI || lk.writes != 0 {
		t.Fatal("two intermediate gears did not latch manual mode")
	}
	lk.pressGear(2)
	lk.pressGear(3)
	c.pollButtons(lk)
	c.reapply(lk)
	cool := thermalReading{CPU: 52, GPU: 42}
	c.applyReading(lk, cool)
	saved, ok := LoadSettings(path)
	if !ok || saved.FanAI || saved.Speed != 3 || c.settings.FanAI ||
		c.settings.Speed != 3 || lk.speed != 3 || lk.writes != 0 {
		t.Fatal("returning to the original gear lost manual boost")
	}

	p := c.settings
	p.FanAI = true
	if err := c.Apply(p); err != nil {
		t.Fatal(err)
	}
	c.applyReading(lk, cool)
	if !c.settings.FanAI || c.settings.Speed != 2 || lk.speed != 2 || lk.writes != 1 {
		t.Fatal("explicit auto resume should allow exactly one downshift")
	}
}

func TestButtonBeforeReapply(t *testing.T) {
	c, lk := newButtonTestController(t, 2)
	c.lastSet = c.buildFrame(c.settings)
	lk.pressGear(1)
	c.reapply(lk)
	c.reapply(lk)
	if c.settings.FanAI || c.settings.Speed != 1 || lk.speed != 1 || lk.writes != 0 {
		t.Fatal("periodic resend overwrote a physical gear change")
	}
}

func TestButtonBeforeLightEdit(t *testing.T) {
	c, lk := newButtonTestController(t, 2)
	lk.pressGear(0)
	if err := c.editSettings(func(p *Settings) { p.Brightness = 6 }); err != nil {
		t.Fatal(err)
	}
	if c.settings.FanAI || c.settings.Speed != 0 || lk.speed != 0 ||
		lk.config[5+offBrightness] != 6 || lk.writes != 1 {
		t.Fatal("light edit did not preserve the physical gear")
	}
}

func TestButtonIsolatedStaleReply(t *testing.T) {
	c, lk := newButtonTestController(t, 1)
	stale := lk.config
	stale[5+offSpeed] = 0
	lk.samples = []Frame{stale}
	hot := thermalReading{CPU: 95}
	c.applyReading(lk, hot)
	if !c.settings.FanAI || c.settings.Speed != 1 || lk.writes != 0 {
		t.Fatal("one stale reply should pause the write without changing mode")
	}
	c.applyReading(lk, hot)
	if !c.settings.FanAI || c.settings.Speed != 3 || lk.speed != 3 || lk.writes != 1 {
		t.Fatal("automatic control did not recover after a stale reply")
	}
}

func TestButtonBetweenDecisionAndWrite(t *testing.T) {
	c, lk := newButtonTestController(t, 2)
	lk.samples = []Frame{lk.config} // 决策前读到原档，写入前才能读到新档。
	lk.pressGear(1)
	c.applyReading(lk, thermalReading{CPU: 95})
	if c.settings.FanAI || c.settings.Speed != 1 || lk.speed != 1 || lk.writes != 0 {
		t.Fatal("automatic write overrode a button during the decision")
	}
}

func TestButtonJustBeforeExplicitResume(t *testing.T) {
	c, lk := newButtonTestController(t, 1)
	c.settings.FanAI = false
	lk.pressGear(2)
	if err := c.editSettings(func(p *Settings) { p.FanAI = true }); err != nil {
		t.Fatal(err)
	}
	c.pollButtons(lk)
	if !c.settings.FanAI || c.settings.Speed != 2 || lk.writes != 0 {
		t.Fatal("an earlier button press cancelled the explicit auto resume")
	}
}

func TestImmediateResumeWithTemperature(t *testing.T) {
	for _, tc := range []struct{ initial, cpu, gpu, target, writes int }{
		{3, 52, 42, 0, 1},
		{0, 70, 66, 2, 1},
		{2, 80, 40, 2, 0},
		{3, 0, 0, 3, 0},
	} {
		c, lk := newButtonTestController(t, byte(tc.initial))
		c.settings.FanAI = false
		c.setMu.Lock()
		err := c.resumeAutoLocked(lk, func() (int, int) { return tc.cpu, tc.gpu })
		c.setMu.Unlock()
		if err != nil || !c.settings.FanAI || c.settings.Speed != tc.target ||
			int(lk.speed) != tc.target || lk.writes != tc.writes {
			t.Fatalf("resume %+v: err=%v, settings=%+v, writes=%d", tc, err, c.settings, lk.writes)
		}
	}
}

func TestResumeYieldsToLaterButton(t *testing.T) {
	c, lk := newButtonTestController(t, 3)
	c.settings.FanAI = false
	c.setMu.Lock()
	err := c.resumeAutoLocked(lk, func() (int, int) {
		lk.pressGear(1)
		return 52, 42
	})
	c.setMu.Unlock()
	if err == nil || c.settings.FanAI || c.settings.Speed != 1 || lk.writes != 0 {
		t.Fatal("a newer physical button press should win")
	}
}

func TestResumeWriteFailure(t *testing.T) {
	c, lk := newButtonTestController(t, 3)
	c.settings.FanAI = false
	lk.failNextSet = true
	c.setMu.Lock()
	err := c.resumeAutoLocked(lk, func() (int, int) { return 52, 42 })
	c.setMu.Unlock()
	if err == nil || c.settings.FanAI || c.settings.Speed != 3 || lk.speed != 3 {
		t.Fatal("resume committed an unconfirmed gear")
	}
}

func TestButtonReconnectAfterUnconfirmedSet(t *testing.T) {
	for _, applied := range []bool{false, true} {
		c, old := newButtonTestController(t, 1)
		c.pendingSet = c.baseFrame
		c.pendingSet[5+offSpeed] = 2
		c.dropLink(old, "lost set acknowledgement")
		next := &buttonTestLink{simLink: newSimLink()}
		if applied {
			next.pressGear(2)
		}
		c.wantConnected = true
		if err := c.startSession(next, "reconnected"); err != nil {
			t.Fatal(err)
		}
		c.setMu.Lock()
		confirmed := c.settings.FanAI && c.pendingSet == (Frame{}) && next.writes == 0
		c.setMu.Unlock()
		if !confirmed {
			t.Fatalf("lost acknowledgement was not resolved (applied=%t)", applied)
		}
		if !applied {
			next.pressGear(2)
			c.pollButtons(next)
			c.setMu.Lock()
			manual := !c.settings.FanAI && c.settings.Speed == 2 && next.writes == 0
			c.setMu.Unlock()
			if !manual {
				t.Fatal("a later button was mistaken for the old unconfirmed write")
			}
		}
		c.Disconnect()
	}
}

func TestConfigReplyMustMatch(t *testing.T) {
	read := LightRead()
	ack := NewFrame(cmdSet, subSet, 0, []byte{0, 3, 9, 2})
	w := &configWaiter{request: read, reply: make(chan Frame, 1)}
	if w.accept(read[:]) || w.accept(ack[:]) || w.accept(read[:8]) {
		t.Fatal("read accepted a loopback, a write echo or a partial frame")
	}
	w.request = ack
	wrong := ack
	wrong[5+offSpeed] = 1
	if w.accept(wrong[:]) || !w.accept(ack[:]) || <-w.reply != ack {
		t.Fatal("write acknowledgement did not match its payload")
	}
}
