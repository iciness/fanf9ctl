//go:build windows

package main

import (
	"fmt"
	"math"
	"strings"
	"unsafe"
)

// Fixed logical layout; all paint coordinates and hit targets use the same transform.
const viewW, viewH = 960, 660

type panel struct {
	*guiApp
	dc   uintptr
	w, h int32
}

func (p panel) x(i int) int32               { return p.viewLeft + int32(i)*p.w/viewW }
func (p panel) y(i int) int32               { return p.viewTop + int32(i)*p.h/viewH }
func (p panel) rect(l, t, r, b int) winRect { return winRect{p.x(l), p.y(t), p.x(r), p.y(b)} }
func coolColor(c uint32) uint32             { return (c >> 16) | (c & 0xff00) | (c&0xff)<<16 }

var (
	penGDI    = modGdi32.NewProc("CreatePen")
	roundGDI  = modGdi32.NewProc("RoundRect")
	moveGDI   = modGdi32.NewProc("MoveToEx")
	lineGDI   = modGdi32.NewProc("LineTo")
	stockGDI  = modGdi32.NewProc("GetStockObject")
	toWindow  = modUser32Gui.NewProc("ScreenToClient")
	grabMouse = modUser32Gui.NewProc("SetCapture")
	freeMouse = modUser32Gui.NewProc("ReleaseCapture")
)
var speedLabels = [4]string{"安静", "平衡", "野兽", "超能"}
var speedHints = [4]string{"≈ 1,375", "≈ 1,975", "≈ 2,510", "≈ 3,000"}
var lightPalette = [8]string{"#ffffff", "#ff4444", "#44ff44", "#4488ff", "#00ffff", "#ff44ff", "#ffff44", "#ff8800"}

func (p panel) box(l, t, r, b, radius int, color uint32) {
	a := p.rect(l, t, r, b)
	if radius <= 0 {
		p.fill(p.dc, a, color)
		return
	}
	brush, _, _ := pCreateSolidBrush.Call(uintptr(color))
	nilPen, _, _ := stockGDI.Call(8) // NULL_PEN
	old, _, _ := pSelectObject.Call(p.dc, brush)
	oldPen, _, _ := pSelectObject.Call(p.dc, nilPen)
	d := min(p.x(2*radius)-p.viewLeft, p.y(2*radius)-p.viewTop)
	roundGDI.Call(p.dc, uintptr(a.Left), uintptr(a.Top), uintptr(a.Right+1), uintptr(a.Bottom+1), uintptr(d), uintptr(d))
	pSelectObject.Call(p.dc, oldPen)
	pSelectObject.Call(p.dc, old)
	pDeleteObject.Call(brush)
}

// card 绘制带细边框的卡片，浅色主题下与页面背景有更清晰的层次。
func (p panel) card(l, t, r, b, radius int) {
	p.box(l, t, r, b, radius, rule)
	p.box(l+1, t+1, r-1, b-1, max(1, radius-1), surface)
}

func (p panel) pen(size int, col uint32) func() {
	pen, _, _ := penGDI.Call(0, uintptr(max(1, p.x(size)-p.viewLeft)), uintptr(col))
	old, _, _ := pSelectObject.Call(p.dc, pen)
	return func() { pSelectObject.Call(p.dc, old); pDeleteObject.Call(pen) }
}
func (p panel) segment(x1, y1, x2, y2 int) {
	moveGDI.Call(p.dc, uintptr(p.x(x1)), uintptr(p.y(y1)), 0)
	lineGDI.Call(p.dc, uintptr(p.x(x2)), uintptr(p.y(y2)))
}
func (p panel) label(s string, l, t, r, b int, font uintptr, col, align uint32) {
	p.text(p.dc, s, p.rect(l, t, r, b), font, col, align|dtVCenter|dtSingleLine|dtEndEllipsis)
}
func (p panel) hit(id string, l, t, r, b int) {
	p.hits = append(p.hits, hotRegion{p.rect(l, t, r, b), id})
}
func (p panel) action(id, s string, l, t, r, b int, on bool) {
	bg, fg := raised, textMain
	if p.hoverID == id {
		bg = hover
	}
	if on {
		bg, fg = mint, ink
		if p.hoverID == id {
			bg = accentHover
		}
	}
	p.box(l, t, r, b, 7, bg)
	p.label(s, l, t, r, b, p.fBody, fg, dtCenter)
	p.hit(id, l, t, r, b)
}

// chip 是表示开关状态的控件；选中时使用柔和的主题色，避免与主要操作按钮抢视觉。
func (p panel) chip(id, s string, l, t, r, b int, on bool) {
	bg, fg := raised, textMain
	if on {
		bg, fg = deepMint, mint
	}
	if p.hoverID == id {
		bg = hover
	}
	p.box(l, t, r, b, 7, bg)
	p.label(s, l, t, r, b, p.fBody, fg, dtCenter)
	p.hit(id, l, t, r, b)
}

func (g *guiApp) paintAll(dc uintptr, w, h int32) {
	if w < 1 || h < 1 {
		return
	}
	// Preserve circular gauges and drag coordinates on wide and tall windows.
	width, height := min(w, h*viewW/viewH), min(h, w*viewH/viewW)
	g.viewWidth, g.viewLeft, g.viewTop = width, (w-width)/2, (h-height)/2
	p := panel{g, dc, width, height}
	snap := g.ctl.Snapshot()
	g.hits = g.hits[:0]
	g.fill(dc, winRect{0, 0, w, h}, ink)
	p.box(0, 65, viewW, 66, 0, rule)
	p.label("风刃 F9", 32, 7, 170, 56, g.fTitle, textMain, 0)
	page := "home"
	if g.curvePage {
		page = "curve"
	} else if g.settingsPage {
		page = "settings"
	}
	for i, tab := range []string{"设备控制", "风扇曲线", "设置"} {
		x := 170 + i*122
		id := []string{"home", "curve", "settings"}[i]
		fg := soft
		if g.hoverID == id {
			fg = textMain
		}
		if id == page {
			fg = mint
			p.box(x+8, 14, x+99, 51, 16, deepMint)
		}
		if i == 1 && g.draftLoaded && (g.draft != g.ctl.GetFanCurve() || g.typing != "") {
			tab += " *"
		}
		p.label(tab, x, 3, x+107, 62, g.fTab, fg, dtCenter)
		p.hit(id, x, 0, x+107, 65)
	}
	status, color := "未连接", soft
	if snap.Connected {
		status, color = "已连接", mint
	}
	if snap.Simulated {
		status, color = "模拟模式", apricot
	}
	if snap.LastError != "" {
		status, color = "连接异常", dangerText
	}
	p.drawAutostart()
	p.label("●  "+status, 737, 12, 832, 54, g.fBody, color, dtRight)
	conn := "连接"
	if snap.Connected {
		conn = "断开"
	}
	p.action("conn", conn, 850, 16, 936, 50, false)
	if g.curvePage {
		p.drawEditor()
		return
	}
	if g.settingsPage {
		p.drawSettings(snap)
		return
	}
	p.dashboard(snap)
}

func (p panel) gauge(rpm int, mode string) {
	// A segmented dial shows the approximate proportion of the nominal 3000 RPM.
	const cx, cy = 181, 229
	for _, on := range []bool{false, true} {
		col := rule
		if on {
			col = mint
		}
		done := p.pen(5, col)
		for i := 0; i < 61; i++ {
			if (rpm > 0 && i <= int(math.Round(float64(rpm)*60/3000))) != on {
				continue
			}
			a := (139 + float64(i)*262/60) * math.Pi / 180
			dx, dy := math.Cos(a), math.Sin(a)
			t := 99.
			if i%5 == 0 {
				t = 92
			}
			p.segment(cx+int(math.Round(t*dx)), cy+int(math.Round(t*dy)), cx+int(math.Round(110*dx)), cy+int(math.Round(110*dy)))
		}
		done()
	}
	s := "—"
	if rpm > 0 {
		s = fmt.Sprint(rpm)
	}
	p.label(s, 89, 180, 273, 247, p.fBig, textMain, dtCenter)
	p.label("RPM", 110, 242, 252, 269, p.fTab, soft, dtCenter)
	p.box(115, 289, 247, 321, 15, deepMint)
	p.label(mode, 115, 289, 247, 321, p.fBody, mint, dtCenter)
}
func (p panel) dashboard(s Snapshot) {
	p.card(24, 84, 338, 461, 14)
	p.label("实时转速", 44, 93, 238, 127, p.fTab, textMain, 0)
	p.label("F9  /  BLE", 217, 95, 317, 126, p.fMono, soft, dtRight)
	gear := clamp(s.Settings.Speed, 0, 3)
	manual := !s.Settings.FanAI
	mode := "自动"
	if manual {
		mode = "手动"
	}
	label := mode + "  ·  " + speedLabels[gear]
	rpm := s.RPM
	if !s.Connected {
		label = "等待连接"
		rpm = 0
	}
	p.gauge(rpm, label)
	p.box(44, 343, 317, 344, 0, rule)
	temps := [2]int{s.CPUTemp, s.GPUTemp}
	for i, name := range []string{"CPU", "GPU"} {
		x := 46 + i*147
		c := mint
		if i == 1 {
			c = apricot
		}
		p.label(name+" 温度", x, 355, x+131, 381, p.fBody, soft, 0)
		if i == 0 {
			// 使用率仍显示为小字，温度成为主读数。
			usage := fmt.Sprintf("负载 %d%%", s.CPU)
			if temps[i] == 0 && s.TempCanEnable {
				usage = "需管理员"
			}
			p.label(usage, x+60, 355, x+131, 381, p.fSmall, soft, dtRight)
		}
		if temps[i] > 0 {
			p.label(fmt.Sprintf("%d°C", temps[i]), x, 384, x+131, 433, p.fRead, c, 0)
		} else if i == 0 && s.TempCanEnable {
			p.label("点击启用", x, 384, x+131, 433, p.fTab, mint, 0)
			p.hit("cputemp", x, 384, x+131, 433)
		} else {
			p.label("—", x, 384, x+131, 433, p.fRead, soft, 0)
		}
	}
	p.box(177, 364, 178, 430, 0, rule)

	p.card(356, 84, 936, 237, 14)
	p.label("风扇模式", 378, 96, 526, 127, p.fTab, textMain, 0)
	source := "固定档位"
	if !manual {
		switch {
		case !s.Connected:
			source = "等待连接"
		case !s.CurveEnabled || (s.CPUTemp == 0 && s.GPUTemp == 0):
			source = "按 CPU 负载调节"
		case s.CPUTemp == 0:
			source = "GPU 温度 + CPU 负载"
		default:
			source = "温度控制"
		}
	}
	p.label(source, 580, 96, 914, 127, p.fBody, soft, dtRight)
	for i := 0; i < 5; i++ {
		x := 378 + i*109
		active := manual && i == gear || !manual && i == 4
		bg, fg, sub := field, textMain, soft
		id := fmt.Sprintf("speed%d", i)
		name, hint := "自动调速", "跟随策略"
		if i < 4 {
			name, hint = speedLabels[i], speedHints[i]
		} else {
			id = "ai"
		}
		if p.hoverID == id {
			bg = hover
		}
		if active {
			bg, fg, sub = mint, ink, ink
		}
		p.box(x, 138, x+100, 202, 8, bg)
		p.label(name, x, 143, x+100, 170, p.fTab, fg, dtCenter)
		p.label(hint, x, 170, x+100, 194, p.fSmall, sub, dtCenter)
		p.hit(id, x, 138, x+100, 202)
	}
	p.label("各档转速为参考值，实际 RPM 以设备读数为准。", 378, 205, 912, 232, p.fSmall, soft, 0)
	p.card(356, 253, 936, 461, 14)
	p.label("灯光", 378, 265, 536, 295, p.fTab, textMain, 0)
	for i, n := range []string{"恒亮", "呼吸", "渐变"} {
		x := 378 + i*182
		p.action(fmt.Sprintf("light%d", i), n, x, 305, x+172, 341, s.Settings.LightMode == i)
	}
	b := clamp(s.Settings.Brightness, 1, 9)
	if p.bright > 0 {
		b = p.bright
	}
	p.label("亮度", 378, 350, 445, 392, p.fBody, soft, 0)
	p.box(444, 369, 858, 374, 3, rule)
	x := 444 + 414*(b-1)/8
	if x > 444 {
		p.box(444, 369, x, 374, 3, mint)
	}
	p.box(x-7, 364, x+7, 378, 7, mint)
	p.hit("bright", 444, 353, 858, 390)
	p.label(fmt.Sprintf("%d / 9", b), 865, 350, 913, 392, p.fBody, textMain, dtRight)
	p.label("颜色", 378, 398, 436, 438, p.fBody, soft, 0)
	if s.Settings.LightMode == lightSteady {
		current := ""
		if n := len(s.Settings.Colors); n > 0 {
			current = s.Settings.Colors[clamp(s.Settings.ColorSel, 0, n-1)]
		}
		for i, hex := range lightPalette {
			x := 445 + 55*i
			r, g, b := parseHexColor(hex)
			col := uint32(r) | uint32(g)<<8 | uint32(b)<<16
			id := fmt.Sprintf("color%d", i)
			if strings.EqualFold(current, hex) || p.hoverID == id {
				p.box(x-4, 398, x+35, 437, 20, textMain)
				p.box(x-2, 400, x+33, 435, 18, surface)
			}
			p.box(x+2, 404, x+29, 431, 14, col)
			p.hit(id, x-4, 398, x+35, 437)
		}
	} else {
		p.label("当前灯效由风扇自动配色", 444, 398, 913, 438, p.fBody, soft, 0)
	}
	p.drawLog(s)
}

func (p panel) drawLog(s Snapshot) {
	p.card(24, 478, 936, 640, 14)
	title, button := "运行记录", "查看报文"
	if p.showRaw {
		title, button = "通信报文", "返回记录"
	}
	p.label(title, 44, 489, 197, 520, p.fTab, textMain, 0)
	p.action("raw", button, 812, 488, 913, 520, false)
	if s.LastError != "" {
		p.label(s.LastError, 197, 489, 795, 520, p.fSmall, dangerText, 0)
	}
	p.box(44, 529, 914, 530, 0, rule)
	var entries []LogEntry
	for i := len(s.Logs) - 1; i >= 0 && len(entries) < 4; i-- {
		e := s.Logs[i]
		if !p.showRaw && e.Dir != "ERR" && e.Dir != "SYS" && !strings.Contains(e.Note, "自动") && !strings.Contains(e.Note, "手动") {
			continue
		}
		if !p.showRaw && e.Dir == "RX" {
			continue
		}
		entries = append(entries, e)
	}
	if len(entries) == 0 {
		p.label("暂无记录", 44, 536, 912, 622, p.fBody, soft, dtCenter)
	}
	for i, e := range entries {
		y := 535 + i*24
		col := soft
		if e.Dir == "ERR" {
			col = dangerText
		} else if e.Dir == "RX" || e.Dir == "SYS" {
			col = mint
		}
		p.label(e.T, 44, y, 152, y+23, p.fMono, soft, 0)
		p.label(e.Dir, 161, y, 212, y+23, p.fMono, col, 0)
		line, font := e.Note, p.fBody
		if p.showRaw && e.Data != "" {
			line, font = e.Data, p.fMono
		}
		if line == "" {
			line = e.Data
		}
		p.label(line, 216, y, 913, y+23, font, textMain, 0)
	}
}

// Keep Windows hit-testing in client coordinates, including capture beyond an edge.
func (g *guiApp) wheelCell(wparam, lparam uintptr) {
	pt := winPoint{int32(int16(lparam)), int32(int16(lparam >> 16))}
	toWindow.Call(g.hwnd, uintptr(unsafe.Pointer(&pt)))
	id := g.hitAt(pt.X, pt.Y)
	if !g.curvePage || !strings.HasPrefix(id, "step:") {
		return
	}
	g.wheelDelta(id[6:], int(int16(wparam>>16)))
}

// A precision touchpad may send several partial deltas for one step.
func (g *guiApp) wheelDelta(field string, delta int) {
	if field != g.wheelField {
		g.wheelField, g.wheelRemainder = field, 0
	}
	g.wheelRemainder += delta
	if steps := g.wheelRemainder / 120; steps != 0 {
		g.wheelRemainder %= 120
		g.nudge(field, steps)
	}
}
