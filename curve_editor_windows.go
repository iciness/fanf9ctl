//go:build windows

package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// The editor keeps an independent draft until the user applies it.
// Stepper ids use (row, column); row 3 contains the emergency fields.
func curveField(v *FanCurve, id string) (*int, int, int) {
	if len(id) != 2 || id[0] < '0' || id[0] > '3' || id[1] < '0' || id[1] > '6' {
		return nil, 0, 0
	}
	row, col := int(id[0]-'0'), int(id[1]-'0')
	if col == 6 {
		return &v.Gears[row], 0, 3
	}
	if row == 3 {
		switch col {
		case 0:
			return &v.EmergencyCPU, 20, 94
		case 1:
			return &v.EmergencyGPU, 20, 84
		case 2:
			return &v.EmergencySec, 0, 10
		}
		return nil, 0, 0
	}
	b := &v.Bands[row]
	switch col {
	case 0:
		return &b.CPUUp, 20, 93
	case 1:
		return &b.GPUUp, 20, 83
	case 2:
		return &b.CPUDown, 20, 92
	case 3:
		return &b.GPUDown, 20, 82
	case 4:
		return &b.RiseSec, 0, 120
	default:
		return &b.FallSec, 0, 600
	}
}

func (p panel) stepper(id string, x, y, width int) {
	val, _, _ := curveField(&p.draft, id)
	if val == nil {
		return
	}
	s := strconv.Itoa(*val)
	if id[1] == '6' {
		n := clamp(*val, 0, 3)
		s = speedLabels[n] + "  " + speedHints[n]
	}
	fg := textMain
	selected := p.activeCell == id
	if selected {
		p.box(x-1, y-1, x+width+1, y+33, 7, mint)
		if p.typing != "" {
			s = p.typing
		}
		fg = mint
	}
	p.box(x, y, x+width, y+32, 6, field)
	if p.hoverID == "step:-"+id {
		p.box(x, y, x+25, y+32, 6, hover)
	}
	if p.hoverID == "step:+"+id {
		p.box(x+width-25, y, x+width, y+32, 6, hover)
	}
	p.label("−", x, y, x+25, y+32, p.fTab, soft, dtCenter)
	p.label("+", x+width-25, y, x+width, y+32, p.fTab, soft, dtCenter)
	p.label(s, x+22, y, x+width-22, y+32, p.fBody, fg, dtCenter)
	p.hit("step:-"+id, x, y, x+25, y+32)
	p.hit("step:="+id, x+25, y, x+width-25, y+32)
	p.hit("step:+"+id, x+width-25, y, x+width, y+32)
}

func (p panel) drawEditor() {
	v := p.draft
	p.card(24, 82, 558, 303, 13)
	p.label("曲线预览", 43, 91, 161, 123, p.fTab, textMain, 0)
	p.label("●  CPU", 178, 91, 252, 123, p.fBody, mint, 0)
	p.label("●  GPU", 254, 91, 329, 123, p.fBody, apricot, 0)
	p.action("graphUp", "升档", 392, 93, 463, 122, !p.descending)
	p.action("graphDown", "降档", 469, 93, 540, 122, p.descending)
	p.drawSteps()
	p.card(575, 82, 936, 303, 13)
	p.label("紧急超能", 595, 91, 738, 123, p.fTab, textMain, 0)
	p.label("任一读数持续达标，直接切到最高档。", 595, 122, 918, 149, p.fBody, soft, 0)
	for i, name := range []string{"CPU  °C", "GPU  °C", "等待  秒"} {
		l := 595 + 110*i
		col := []uint32{mint, apricot, soft}[i]
		p.label(name, l, 151, l+101, 179, p.fSmall, col, dtCenter)
		p.stepper("3"+strconv.Itoa(i), l, 181, 101)
	}
	p.box(595, 227, 916, 228, 0, rule)
	p.label("CPU ≥ 95°C 或 GPU ≥ 85°C 时立即超能", 595, 236, 920, 264, p.fBody, textMain, 0)
	p.label("仅自动温控生效。等待设为 0 秒即刻响应。", 595, 263, 920, 289, p.fSmall, soft, 0)

	p.card(24, 318, 936, 570, 13)
	p.label("温区", 43, 326, 107, 358, p.fBody, soft, 0)
	p.label("目标档位  /  参考 RPM", 104, 326, 288, 358, p.fSmall, soft, dtCenter)
	for i, name := range []string{"CPU 升 °C", "GPU 升 °C", "CPU 降 °C", "GPU 降 °C", "升档秒数", "降档秒数"} {
		x := 302 + 103*i
		color := soft
		if i < 4 {
			color = []uint32{mint, apricot}[i%2]
		}
		p.label(name, x, 326, x+95, 358, p.fSmall, color, dtCenter)
	}
	p.box(43, 362, 917, 363, 0, rule)
	for i, name := range []string{"基础", "一级", "二级", "三级"} {
		y := 374 + i*46
		p.label(name, 44, y, 99, y+32, p.fBody, textMain, 0)
		p.stepper(strconv.Itoa(i)+"6", 105, y, 181)
		if i == 0 {
			p.label("升档看任一温度，降档需同时冷却。相邻温区可选相同档位。", 304, y, 914, y+32, p.fBody, soft, 0)
			continue
		}
		for j := 0; j < 6; j++ {
			p.stepper(fmt.Sprintf("%d%d", i-1, j), 302+103*j, y, 95)
		}
	}
	msg, fg := "可拖动图中圆点，或点数字后键入数值，按回车确认。", soft
	if !alwaysUseTemperature && !v.Enabled {
		msg = "温控已关，自动模式使用 CPU 负载。开启温控并应用后使用曲线。"
	}
	if p.activeCell != "" {
		_, lo, hi := curveField(&p.draft, p.activeCell)
		msg = fmt.Sprintf("范围 %d–%d    ↑ ↓ 微调    Enter 确认    Esc 取消", lo, hi)
		if strings.HasSuffix(p.activeCell, "6") {
			msg = "用 − / + 选择档位，从上至下的转速不能降低。"
		}
	}
	if err := v.Validate(); err != nil {
		msg, fg = err.Error(), dangerText
	}
	if p.notice != "" && time.Now().Before(p.noticeUntil) {
		msg, fg = p.notice, mint
		if p.failed {
			fg = dangerText
		}
	}
	p.label(msg, 25, 582, 546, 644, p.fBody, fg, 0)
	// 温控是整条曲线的开关，与紧急超能参数无关，放在底部操作栏单独操作。
	if alwaysUseTemperature {
		p.label("温控 · 开", 554, 592, 654, 634, p.fBody, apricot, dtCenter)
	} else {
		s := "温控 · 关"
		if v.Enabled {
			s = "温控 · 开"
		}
		p.chip("toggleSource", s, 554, 592, 654, 634, v.Enabled)
	}
	p.box(662, 600, 663, 626, 0, rule)
	p.action("factory", "恢复默认", 670, 592, 754, 634, false)
	discard := "撤销修改"
	if p.canUndoReset() {
		discard = "撤销重置"
	}
	p.action("discard", discard, 762, 592, 846, 634, false)
	p.action("apply", "应用曲线", 854, 592, 936, 634, true)
}

const chartL, chartR = 98, 526

func graphX(temp int) int { return chartL + (clamp(temp, 20, 100)-20)*(chartR-chartL)/80 }
func graphY(gear int) int { return 257 - clamp(gear, 0, 3)*39 }
func (p panel) drawSteps() {
	for i, name := range speedLabels {
		y := graphY(i)
		p.box(chartL, y, chartR, y+1, 0, rule)
		p.label(name, 38, y-12, 82, y+12, p.fSmall, soft, dtRight)
	}
	for i := 20; i <= 100; i += 20 {
		x := graphX(i)
		p.label(fmt.Sprintf("%d°", i), x-24, 270, x+24, 294, p.fSmall, soft, dtCenter)
	}
	for source := 0; source < 2; source++ {
		col := []uint32{mint, apricot}[source]
		offset := source*4 - 2
		curveCol := source
		if p.descending {
			curveCol += 2
		}
		x, y := chartL, graphY(p.draft.Gears[0])+offset
		done := p.pen(2, col)
		for i := 0; i < 3; i++ {
			id := fmt.Sprintf("%d%d", i, curveCol)
			val, _, _ := curveField(&p.draft, id)
			nx, ny := graphX(*val), graphY(p.draft.Gears[i+1])+offset
			p.segment(x, y, nx, y)
			p.segment(nx, y, nx, ny)
			// Offset coincident handles when several temperature bands use the same gear.
			cy := (y + ny) / 2
			other, _, _ := curveField(&p.draft, fmt.Sprintf("%d%d", i, curveCol^1))
			if y == ny || absGap(graphX(*other), nx) < 16 {
				cy += source*14 - 7
			}
			radius := 5
			if p.hoverID == "dot:"+id || p.activeCell == id {
				radius = 7
			}
			p.box(nx-radius, cy-radius, nx+radius, cy+radius, radius, col)
			p.box(nx-2, cy-2, nx+2, cy+2, 2, surface)
			p.hit("dot:"+id, nx-8, cy-8, nx+8, cy+8)
			x, y = nx, ny
		}
		p.segment(x, y, chartR, y)
		done()
	}
}

func absGap(a, b int) int {
	if a < b {
		return b - a
	}
	return a - b
}

func (g *guiApp) canUndoReset() bool {
	return g.beforeReset != nil && g.draft == g.ctl.GetFanCurve()
}

func (g *guiApp) feedback(s string, failed bool) {
	g.notice, g.failed, g.noticeUntil = s, failed, time.Now().Add(4*time.Second)
}
func (g *guiApp) finishEntry() {
	if g.typing != "" {
		if ptr, _, _ := curveField(&g.draft, g.activeCell); ptr != nil {
			if n, err := strconv.Atoi(g.typing); err == nil {
				*ptr = n
			}
		}
	}
	g.activeCell, g.typing = "", ""
}
func (g *guiApp) nudge(id string, delta int) {
	g.finishEntry()
	if ptr, lo, hi := curveField(&g.draft, id); ptr != nil {
		*ptr = clamp(*ptr+delta, lo, hi)
		g.activeCell = id
		g.notice = ""
	}
}
func (g *guiApp) curveKey(key uintptr) bool {
	if !g.curvePage || g.activeCell == "" {
		return false
	}
	switch key {
	case 27:
		g.activeCell, g.typing = "", ""
	case 13:
		g.finishEntry()
	case 38, 39:
		g.nudge(g.activeCell, 1)
	case 37, 40:
		g.nudge(g.activeCell, -1)
	case 8:
		if len(g.typing) > 0 {
			g.typing = g.typing[:len(g.typing)-1]
		}
	default:
		if key >= 96 && key <= 105 {
			key -= 48
		}
		if key < 48 || key > 57 || strings.HasSuffix(g.activeCell, "6") {
			return false
		}
		if len(g.typing) < 3 {
			g.typing += string(rune(key))
			g.notice = ""
		}
	}
	return true
}
func (g *guiApp) dragPoint(x int32) {
	if g.dragField == "" || g.viewWidth <= 0 {
		return
	}
	temp := mathRoundTemp(x-g.viewLeft, g.viewWidth)
	if ptr, lo, hi := curveField(&g.draft, g.dragField); ptr != nil {
		*ptr = clamp(temp, lo, hi)
		g.notice = ""
	}
}
func mathRoundTemp(x, w int32) int {
	return 20 + int(math.Round((float64(x)*viewW/float64(w)-chartL)*80/(chartR-chartL)))
}
func (g *guiApp) editorClick(id string) bool {
	g.finishEntry()
	switch id {
	case "home":
		g.curvePage = false
		g.settingsPage = false
	case "curve":
		if !g.draftLoaded {
			g.draft = g.ctl.GetFanCurve()
			g.draftLoaded = true
		}
		g.curvePage = true
		g.settingsPage = false
	case "settings":
		g.curvePage = false
		g.settingsPage = true
		g.startTempServiceRefresh()
	case "raw":
		g.showRaw = !g.showRaw
	case "graphUp", "graphDown":
		g.descending = id == "graphDown"
	case "toggleSource":
		if !alwaysUseTemperature {
			g.draft.Enabled = !g.draft.Enabled
			if g.draft.Enabled {
				g.feedback("温控已开启，点击「应用曲线」后生效", false)
			} else {
				g.feedback("温控已关闭，点击「应用曲线」后改为使用 CPU 负载", false)
			}
		}
	case "discard", "factory", "apply":
		old := g.ctl.GetFanCurve()
		v := g.draft
		msg := "曲线已保存，自动调速将使用新设置"
		switch id {
		case "factory":
			v = DefaultFanCurve()
			v.Enabled = old.Enabled
			msg = "已恢复默认曲线和延时，调速模式保持不变"
		case "discard":
			if !g.canUndoReset() {
				g.draft = old
				g.feedback("已恢复至上次保存的设置", false)
				return true
			}
			v = *g.beforeReset
			msg = "已恢复重置前的曲线和延时"
		case "apply":
			if !v.Enabled {
				msg = "曲线已保存，当前仍使用 CPU 负载策略"
			}
		}
		if err := g.ctl.SetFanCurve(v); err != nil {
			g.feedback(err.Error(), true)
		} else {
			g.draft = g.ctl.GetFanCurve()
			if id == "factory" {
				if old != g.draft {
					g.beforeReset = &old
				}
			} else {
				g.beforeReset = nil
			}
			g.feedback(msg, false)
		}
	default:
		if strings.HasPrefix(id, "step:") && len(id) == 8 {
			g.notice = ""
			switch id[5] {
			case '+':
				g.nudge(id[6:], 1)
			case '-':
				g.nudge(id[6:], -1)
			case '=':
				g.activeCell = id[6:]
			}
		} else if strings.HasPrefix(id, "dot:") {
			g.dragField = id[4:]
			g.activeCell = g.dragField
			grabMouse.Call(g.hwnd)
		} else {
			return false
		}
	}
	return true
}
