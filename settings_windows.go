//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// settingsState 保存设置页上的温度服务状态。查询和安装/卸载都可能耗时，
// 因此在后台 goroutine 中执行，避免卡住窗口消息循环。
type settingsState struct {
	mu         sync.Mutex
	info       tempServiceInfo
	pawn       tempServiceInfo
	loaded     bool
	notice     string
	busy       bool
	refreshing atomic.Bool
}

func (g *guiApp) tempServiceView() (info, pawn tempServiceInfo, notice string, busy, loaded bool) {
	g.svc.mu.Lock()
	defer g.svc.mu.Unlock()
	return g.svc.info, g.svc.pawn, g.svc.notice, g.svc.busy, g.svc.loaded
}

func (g *guiApp) invalidateSettings() {
	if g.hwnd != 0 {
		pInvalidateRect.Call(g.hwnd, 0, 0)
	}
}

// startTempServiceRefresh 只刷新服务状态，不启动或停止服务。
func (g *guiApp) startTempServiceRefresh() {
	g.svc.mu.Lock()
	if g.svc.busy {
		g.svc.mu.Unlock()
		return
	}
	g.svc.mu.Unlock()
	if !g.svc.refreshing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		info := queryTempService()
		pawn := queryPawnIOStatus()
		g.svc.mu.Lock()
		if !g.svc.busy {
			g.svc.info = info
			g.svc.pawn = pawn
			g.svc.loaded = true
		}
		g.svc.refreshing.Store(false)
		g.svc.mu.Unlock()
		g.invalidateSettings()
	}()
}

func (g *guiApp) finishTempServiceAction(msg string) {
	g.svc.mu.Lock()
	g.svc.busy = false
	g.svc.notice = msg
	g.svc.loaded = true
	g.svc.mu.Unlock()
	g.invalidateSettings()
}

// runTempServiceAction 通过 UAC 启动安装/卸载命令，并轮询服务状态直到完成或超时。
func (g *guiApp) runTempServiceAction(install bool) {
	if g.standalone {
		return
	}
	g.svc.mu.Lock()
	g.svc.busy = true
	g.svc.loaded = true
	if install {
		g.svc.notice = "正在请求管理员权限并安装温度服务…"
	} else {
		g.svc.notice = "正在请求管理员权限并卸载温度服务…"
	}
	g.svc.mu.Unlock()
	g.invalidateSettings()

	flag := "install-temp-service"
	if !install {
		flag = "uninstall-temp-service"
	}
	if err := launchTempServiceCommand(flag); err != nil {
		g.finishTempServiceAction("操作未完成：" + err.Error())
		return
	}

	deadline := time.Now().Add(25 * time.Second)
	info := queryTempService()
	for {
		g.svc.mu.Lock()
		g.svc.info = info
		g.svc.loaded = true
		g.svc.mu.Unlock()
		if (install && info.Running) || (!install && !info.Installed) || time.Now().After(deadline) {
			break
		}
		time.Sleep(400 * time.Millisecond)
		info = queryTempService()
	}

	pawn := queryPawnIOStatus()
	g.svc.mu.Lock()
	g.svc.info = info
	g.svc.pawn = pawn
	g.svc.loaded = true
	switch {
	case install && info.Running:
		g.svc.notice = "温度服务已安装并启动"
	case !install && !info.Installed:
		g.svc.notice = "温度服务已停止并移除"
	case info.Err != "":
		g.svc.notice = "操作后状态检测失败：" + info.Err
	case install:
		g.svc.notice = "安装未完成，当前状态：" + info.State
	default:
		g.svc.notice = "卸载未完成，当前状态：" + info.State
	}
	g.svc.busy = false
	g.svc.mu.Unlock()
	g.invalidateSettings()
}

func (p panel) settingsButton(id, label string, l, t, r, b int, enabled, primary bool) {
	bg, fg := raised, textMain
	if primary {
		bg, fg = mint, ink
	}
	if !enabled {
		bg, fg = field, soft
	}
	if enabled && p.hoverID == id {
		if primary {
			bg = accentHover
		} else {
			bg = hover
		}
	}
	p.box(l, t, r, b, 7, bg)
	p.label(label, l, t, r, b, p.fBody, fg, dtCenter)
	if enabled {
		p.hit(id, l, t, r, b)
	}
}

func readServiceCopyVersion() string {
	if raw, err := os.ReadFile(tempServiceVersionPath()); err == nil {
		if v := strings.TrimSpace(string(raw)); v != "" {
			return v
		}
	}
	// 旧版服务副本没有 version.txt 时，退回到服务随温度一起发布的版本字段。
	raw, err := os.ReadFile(cpuTempSamplePath())
	if err != nil {
		return ""
	}
	var s cpuTempSample
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return strings.TrimSpace(s.Version)
}

func (p panel) drawSettings(s Snapshot) {
	info, pawn, notice, busy, loaded := p.tempServiceView()
	p.card(24, 84, 936, 640, 14)
	p.label("温度采集服务", 48, 96, 520, 130, p.fTab, textMain, 0)

	status, statusColor := "检测中…", soft
	if loaded {
		status = info.State
		if status == "" {
			status = "未知"
		}
		switch {
		case info.Running:
			statusColor = mint
		case info.Err != "":
			statusColor = dangerText
		case info.Installed:
			statusColor = apricot
		default:
			statusColor = soft
		}
	}
	if busy {
		status = "处理中…"
		statusColor = apricot
	}
	p.box(580, 98, 720, 134, 16, field)
	p.label("●  "+status, 590, 98, 710, 134, p.fBody, statusColor, dtCenter)
	p.label("主题", 736, 98, 790, 134, p.fSmall, soft, dtRight)
	p.action("theme-light", "浅色", 796, 100, 850, 132, activeTheme == "light")
	p.action("theme-dark", "深色", 856, 100, 910, 132, activeTheme == "dark")

	p.label("只读采集 CPU 温度并通过命名共享内存发布给界面，不再每秒写磁盘。", 48, 144, 912, 170, p.fBody, textMain, 0)
	p.label("不访问蓝牙或网络；仅安装/卸载时请求一次管理员权限，安装后直连和自启不再弹 UAC。", 48, 174, 912, 200, p.fBody, soft, 0)
	p.box(48, 214, 912, 215, 0, rule)
	p.label("服务信息", 48, 222, 300, 250, p.fTab, textMain, 0)

	serviceVer := ""
	if info.Installed {
		serviceVer = readServiceCopyVersion()
	}
	serviceVerText, serviceVerColor := "—", soft
	if info.Installed {
		if serviceVer == "" {
			serviceVerText = "未知（服务尚未报告版本）"
		} else {
			serviceVerText = serviceVer
			serviceVerColor = textMain
			if serviceVer != version {
				serviceVerColor = apricot
			}
		}
	}
	appVer := version
	if appVer == "" {
		appVer = "dev"
	}
	updateText, updateColor := appVer+"（服务未安装）", textMain
	if info.Installed {
		switch {
		case serviceVer == "":
			updateText = appVer + "（无法判断）"
			updateColor = soft
		case serviceVer == appVer:
			updateText = appVer + "（已是最新）"
			updateColor = mint
		default:
			updateText = appVer + "（有可用更新）"
			updateColor = apricot
		}
	}

	sampleChannel, sampleCPU := tempSampleChannelInfo(time.Now())
	sample, sampleColor := "暂无有效样本", soft
	if sampleCPU > 0 {
		sample = fmt.Sprintf("CPU %d°C", sampleCPU)
		sampleColor = mint
	}

	rows := []struct {
		label, value string
		color        uint32
		mono         bool
		valueSmall   bool
	}{
		{"服务名称", tempServiceName, textMain, true, false},
		{"服务副本版本", serviceVerText, serviceVerColor, false, false},
		{"可更新版本", updateText, updateColor, false, false},
		{"服务副本", tempServiceExePath(), textMain, false, true},
		{"温度传递", sampleChannel, textMain, false, true},
		{"当前样本", sample, sampleColor, false, false},
	}
	rowY := 254
	for _, row := range rows {
		p.label(row.label, 48, rowY, 168, rowY+26, p.fBody, soft, 0)
		font := p.fBody
		if row.mono {
			font = p.fMono
		} else if row.valueSmall {
			font = p.fSmall
		}
		p.label(row.value, 176, rowY, 912, rowY+26, font, row.color, 0)
		rowY += 27
	}

	// PawnIO 驱动状态单独一行。
	p.label("PawnIO 驱动", 48, rowY, 168, rowY+26, p.fBody, soft, 0)
	pawnText, pawnColor := "检测中…", soft
	if loaded {
		switch {
		case pawn.Err != "":
			pawnText, pawnColor = "检测失败："+pawn.Err, dangerText
		case !pawn.Installed:
			pawnText, pawnColor = "未安装", soft
		default:
			pawnText = pawn.State
			if pawn.Version != "" {
				pawnText += "  ·  v" + pawn.Version
			}
			if pawn.Running {
				pawnColor = mint
			} else {
				pawnColor = apricot
			}
		}
	}
	p.label(pawnText, 176, rowY, 912, rowY+26, p.fBody, pawnColor, 0)
	rowY += 27

	canManage := !p.standalone && !busy
	p.settingsButton("svc-install", "安装 / 更新服务", 48, rowY+10, 268, rowY+50, canManage, true)
	p.settingsButton("svc-uninstall", "卸载服务", 284, rowY+10, 464, rowY+50, canManage && info.Installed, false)
	p.settingsButton("svc-refresh", "刷新状态", 480, rowY+10, 640, rowY+50, !p.standalone && !busy, false)

	msg := notice
	if msg == "" && info.Err != "" {
		msg = info.Err
	}
	if msg == "" && pawn.Err != "" {
		msg = "PawnIO 状态检测失败：" + pawn.Err
	}
	if p.standalone {
		msg = "独立会话不能管理系统温度服务；请在默认启动的程序中操作。"
	}
	if msg != "" {
		col := textMain
		if strings.Contains(msg, "失败") || strings.Contains(msg, "未完成") || strings.Contains(msg, "不能") || strings.Contains(msg, "取消") {
			col = dangerText
		} else if strings.Contains(msg, "已安装") || strings.Contains(msg, "已停止") || strings.Contains(msg, "移除") {
			col = mint
		}
		p.label(msg, 48, rowY+62, 912, rowY+92, p.fBody, col, 0)
	}

	p.label("服务只读取 CPU 温度并发布样本，不访问蓝牙或网络。", 48, 556, 912, 582, p.fSmall, soft, 0)
	p.label("更新 fanf9ctl 后点击「安装 / 更新服务」；版本不一致时上方会提示有可用更新。", 48, 586, 912, 612, p.fSmall, soft, 0)
	p.label("PawnIO 驱动未运行或未安装时 CPU 温度不可用；安装与卸载服务会请求 UAC。", 48, 614, 912, 638, p.fSmall, soft, 0)
}
