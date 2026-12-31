//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCurveEditorApplyResetAndUndo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "curve.json")
	c := &Controller{curve: DefaultFanCurve(), curvePath: path, settings: defaultSettings()}
	c.settings.FanAI = false
	g := &guiApp{ctl: c, viewWidth: viewW}
	click := func(id string) {
		t.Helper()
		if !g.editorClick(id) {
			t.Fatalf("unhandled click %q", id)
		}
	}
	assertSaved := func(want FanCurve) {
		t.Helper()
		got, err := readFanCurve(path, false)
		if err != nil || got != want || c.GetFanCurve() != want || c.settings.FanAI {
			t.Fatalf("unexpected active or saved curve %+v, err=%v, auto=%v", got, err, c.settings.FanAI)
		}
	}
	click("curve")
	if !g.draft.Enabled {
		click("toggleSource")
	}
	click("step:=00")
	g.curveKey('6')
	g.curveKey('6')
	g.curveKey(13)
	click("step:-16")
	g.wheelDelta("32", 60)
	if g.draft.EmergencySec != 2 {
		t.Fatal("partial wheel delta changed field")
	}
	g.wheelDelta("32", 60)
	g.dragField = "01"
	g.dragPoint(int32(graphX(56)))
	g.dragField = ""
	want := DefaultFanCurve()
	want.Enabled = true
	want.Gears[1] = 0
	want.Bands[0].CPUUp, want.Bands[0].GPUUp, want.EmergencySec = 66, 56, 3
	if g.draft != want || c.GetFanCurve() != DefaultFanCurve() {
		t.Fatalf("draft %+v", g.draft)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("editing must not write settings")
	}
	click("apply")
	assertSaved(want)
	click("graphDown")
	click("step:=02")
	g.curveKey('9')
	g.curveKey('9')
	click("apply")
	if !g.failed || !g.descending {
		t.Fatal("invalid threshold must be rejected")
	}
	assertSaved(want)
	click("discard")
	if g.draft != want {
		t.Fatal("discard did not restore previous curve")
	}
	click("factory")
	factory := DefaultFanCurve()
	factory.Enabled = true
	assertSaved(factory)
	if !g.canUndoReset() {
		t.Fatal("expected undo after reset")
	}
	click("discard")
	assertSaved(want)
	click("factory")
	assertSaved(factory)
	click("step:=32")
	g.curveKey('7')
	g.curveKey(27)
	click("apply")
	assertSaved(factory)
}
