//go:build windows

package main

// Only read the Run entry on activation, on menu open and after changes.
// The regular temperature/paint loop should never access the registry.
func (g *guiApp) refreshAutostart() {
	if g.standalone {
		return
	}
	g.startOnLogin, g.startErr = readAutostart()
}

func (g *guiApp) toggleAutostart() {
	if g.standalone {
		return
	}
	want := !g.startOnLogin
	err := setAutostart(want)
	g.refreshAutostart()
	pInvalidateRect.Call(g.hwnd, 0, 0)
	if err != nil {
		showFatal("无法更改开机自启。\n" + err.Error())
		return
	}
	uiLog("开机自启 -> %v", want)
}

// The knob position conveys state independently of color.
func (p panel) drawAutostart() {
	const left, right = 603, 730
	bg, fg, track, knob := ink, soft, hover, textMain
	if !p.standalone {
		p.hit("autostart", left, 12, right, 54)
		if p.hoverID == "autostart" {
			bg, fg = raised, textMain
		}
	}
	p.box(left, 14, right, 52, 8, bg)
	if p.startErr != nil {
		p.label("开机自启  !", left, 14, right, 52, p.fBody, apricot, dtCenter)
		return
	}
	x := 681
	if p.standalone {
		track, knob = raised, soft
	} else if p.startOnLogin {
		x, track, knob, fg = 699, mint, ink, textMain
	}
	p.label("开机自启", left+9, 12, 675, 54, p.fBody, fg, 0)
	p.box(678, 23, 716, 43, 10, track)
	p.box(x, 26, x+14, 40, 7, knob)
}
