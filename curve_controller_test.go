package main

import (
	"testing"
	"time"
)

func (c *Controller) applyReading(lk link, r thermalReading) {
	c.setMu.Lock()
	defer c.setMu.Unlock()
	c.applyReadingLocked(lk, r)
}

func TestEmergencyRetryWithoutReapply(t *testing.T) {
	c, lk := newButtonTestController(t, 0)
	lk.failNextSet = true
	c.cfg.ReapplyMS = 0
	previous := c.buildFrame(c.settings)
	c.lastSet = previous
	hot := thermalReading{CPU: 95}
	c.applyReading(lk, hot)
	if c.settings.Speed != 0 || lk.speed != 0 || c.lastSet != previous || lk.writes != 1 {
		t.Fatal("failed write reported as applied")
	}
	c.applyReading(lk, hot)
	if c.settings.Speed != 3 || lk.speed != 3 || c.lastSet[5+offSpeed] != 3 || lk.writes != 2 || c.lastErr != "" {
		t.Fatal("failed to retry emergency gear")
	}
	c.settings.FanAI = false
	c.settings.Speed = 1
	lk.pressGear(1)
	c.applyReading(lk, hot)
	if c.settings.Speed != 1 || lk.speed != 1 || c.settings.FanAI || lk.writes != 2 {
		t.Fatal("automatic policy overrode manual control")
	}
}

func TestSimulationCurveGears(t *testing.T) {
	sim := newSimLink()
	defer sim.Close()
	c := &Controller{cfg: defaultConfig()}
	s := defaultSettings()
	for gear := 0; gear < 4; gear++ {
		s.Speed = gear
		set := c.buildFrame(s)
		if err := sim.Write(set[:]); err != nil {
			t.Fatal(err)
		}
		read := LightRead()
		if err := sim.Write(read[:]); err != nil {
			t.Fatal(err)
		}
		timeout := time.After(time.Second)
		for {
			select {
			case b := <-sim.Notifications():
				lc, ok := ParseLightConfig(b)
				if !ok {
					continue
				}
				if int(lc.Speed) != gear {
					t.Fatalf("simulated gear %d, expected %d", lc.Speed, gear)
				}
			case <-timeout:
				t.Fatal("no simulated reply")
			}
			break
		}
	}
}
