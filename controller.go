package main

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// DeviceInfo 描述一个已配对的 BLE 设备实例（每个 GATT 服务可能出现一条）。
type DeviceInfo struct {
	Address string `json:"address"` // 蓝牙地址，如 aa:bb:cc:dd:ee:ff
	Name    string `json:"name"`    // 注册表里的友好名
	Service string `json:"service"` // 该接口对应的主服务 UUID
	Path    string `json:"path"`    // 设备接口路径
}

// CharInfo 用于在 UI 里展示发现到的服务/特征。
type CharInfo struct {
	Service  string `json:"service"`
	UUID     string `json:"uuid"`
	Props    string `json:"props"`
	Notified bool   `json:"notified"`
	Writable bool   `json:"writable"`
}

// LinkInfo 是连接的可展示信息。
type LinkInfo struct {
	Address string     `json:"address"`
	Write   string     `json:"writeChar"`
	Notify  string     `json:"notifyChar"`
	Chars   []CharInfo `json:"chars"`
}

// link 抽象"一条可用的设备链路"，便于在没有硬件时用模拟器跑通 UI。
type link interface {
	Write([]byte) error
	Notifications() <-chan []byte
	Close() error
	Describe() LinkInfo
}

// LogEntry 是界面上的一行日志。
type LogEntry struct {
	T    string `json:"t"`
	Dir  string `json:"dir"` // TX / RX / SYS / ERR
	Data string `json:"data"`
	Note string `json:"note"`
}

// Settings 是当前要下发的业务参数。
type Settings struct {
	FanAI      bool     `json:"fanAI"`      // true=AI模式, false=固定转速
	Speed      int      `json:"speed"`      // 0..3 安静/平衡/野兽/超能
	LightMode  int      `json:"lightMode"`  // 0..3 恒亮/呼吸/渐变/动态光效
	Brightness int      `json:"brightness"` // 1..9
	Colors     []string `json:"colors"`     // "#RRGGBB"
	ColorSel   int      `json:"colorSel"`
}

func defaultSettings() Settings {
	return Settings{
		FanAI:      false,
		Speed:      1,
		LightMode:  0,
		Brightness: 9,
		Colors:     []string{"#ffffff", "#ff0000", "#00ff00", "#0000ff"},
		ColorSel:   0,
	}
}

// Snapshot 是给前端轮询的完整状态。
type Snapshot struct {
	Connected     bool         `json:"connected"`
	Simulated     bool         `json:"simulated"`
	Devices       []DeviceInfo `json:"devices"`
	Link          LinkInfo     `json:"link"`
	RPM           int          `json:"rpm"`
	Status        string       `json:"status"`
	LastError     string       `json:"lastError"`
	Settings      Settings     `json:"settings"`
	LastSetHex    string       `json:"lastSetHex"`
	CPU           int          `json:"cpu"`
	CPUTemp       int          `json:"cpuTemp"`
	GPUTemp       int          `json:"gpuTemp"`
	TempCanEnable bool         `json:"tempCanEnable,omitempty"`
	CurveEnabled  bool         `json:"curveEnabled"`
	TempLabel     string       `json:"tempLabel,omitempty"`
	Logs          []LogEntry   `json:"logs"`
	Config        *Config      `json:"config"`
}

// Controller 串起协议、链路和 UI 状态。
type Controller struct {
	cfg *Config
	sim bool

	setMu    sync.Mutex // 串行下发自动档、手动配置和周期重发，蓝牙写入时不持有 mu
	mu       sync.Mutex
	lk       link
	status   string
	lastErr  string
	rpm      int
	settings Settings
	logs     []LogEntry
	lastSet  Frame
	stopCh   chan struct{}

	waiter                 *configWaiter
	baseFrame              Frame // 最近一次已核实的设备配置，独立于允许重发的 lastSet
	pendingSet             Frame
	lastWrite, followUntil time.Time
	configFails            int

	auto      autoGear
	curve     FanCurve
	curvePath string

	// 独立于蓝牙和自动模式的温度显示采样
	temps         thermalReading
	tempsAt       time.Time
	tempCanEnable bool

	// 上次保存的设置，用来避免重复写盘；restored 表示启动时恢复自文件
	lastSaved Settings
	restored  bool
	statePath string

	devices []DeviceInfo

	// 连接意图：用户在界面上点「连接」后为 true，点「断开」后为 false。
	// 掉线或开机时没连上，只要意图还是 true 就自动重试。
	wantConnected bool
	connecting    bool
	match         string
	lastGood      string // 上次握手成功的设备地址，重连时优先尝试
	quiet         bool   // 自动重试期间不刷日志
	sendFails     int    // 连续写失败次数，够了就判定链路已断
	setFails      int    // 档位写入单独计数，成功读档不能掩盖连续的设置失败
}

// NewController 创建控制器。initial 是上次保存的设置（没有就传 defaultSettings）。
// restored 为 true 表示这是用户上次的选择，连上后要主动下发、而不是按设备现状覆盖。
func NewController(cfg *Config, sim bool, initial Settings, restored bool, configDir ...string) *Controller {
	c := &Controller{
		cfg:           cfg,
		sim:           sim,
		settings:      initial,
		lastSaved:     initial,
		restored:      restored,
		logs:          make([]LogEntry, 0, 256),
		status:        "未连接",
		wantConnected: true,
	}
	dir := exeDir()
	if len(configDir) > 0 && configDir[0] != "" {
		dir = configDir[0]
	}
	c.initFanCurve(dir, cfg != nil && cfg.UseAfterburner)
	go c.retryLoop()
	return c
}

func (c *Controller) addLog(dir, data, note string) {
	if c.quiet {
		return
	}
	c.logs = append(c.logs, LogEntry{
		T:    time.Now().Format("15:04:05.000"),
		Dir:  dir,
		Data: data,
		Note: note,
	})
	if len(c.logs) > 400 {
		c.logs = c.logs[len(c.logs)-400:]
	}
}

// Snapshot 生成前端状态。
func (c *Controller) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	s := Settings{
		FanAI:      c.settings.FanAI,
		Speed:      c.settings.Speed,
		LightMode:  c.settings.LightMode,
		Brightness: c.settings.Brightness,
		Colors:     append([]string(nil), c.settings.Colors...),
		ColorSel:   c.settings.ColorSel,
	}
	snap := Snapshot{
		Connected:     c.lk != nil,
		Simulated:     c.sim,
		Devices:       append([]DeviceInfo(nil), c.devices...),
		RPM:           c.rpm,
		Status:        c.status,
		LastError:     c.lastErr,
		CPU:           cpuLoad(),
		CPUTemp:       c.temps.CPU,
		GPUTemp:       c.temps.GPU,
		TempCanEnable: c.tempCanEnable,
		CurveEnabled:  c.curve.Enabled,
		TempLabel:     c.temps.label(),
		Settings:      s,
		Logs:          append([]LogEntry(nil), c.logs...),
		Config:        c.cfg,
	}
	if c.lk != nil {
		snap.Link = c.lk.Describe()
	}
	if c.lastSet[0] != 0 {
		snap.LastSetHex = c.lastSet.Hex()
	}
	return snap
}

// Connect 按设备名/地址匹配并建立链路。
func (c *Controller) Connect(match string) error {
	c.mu.Lock()
	if c.lk != nil {
		c.mu.Unlock()
		return fmt.Errorf("已经连接")
	}
	if c.connecting {
		c.mu.Unlock()
		return fmt.Errorf("正在连接中")
	}
	c.connecting = true
	c.wantConnected = true
	c.auto = autoGear{}
	c.match = match
	sim := c.sim
	c.status = "正在连接…"
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.connecting = false
		c.mu.Unlock()
	}()

	if sim {
		return c.startSession(newSimLink(), "已连接（模拟设备）")
	}

	devs, err := ListDevices()
	if err != nil {
		c.fail("枚举蓝牙设备失败: " + err.Error())
		return err
	}
	c.mu.Lock()
	c.devices = devs
	c.mu.Unlock()

	if len(devs) == 0 {
		err := fmt.Errorf("系统里没有已配对的 BLE 设备。请先在 Windows 设置里配对散热器")
		c.fail(err.Error())
		return err
	}

	// 同名设备可能不止一个：系统里残留的旧配对、或换新过的另一台，都会各留
	// 一条 BLE 接口。只取第一条的话，旧设备即使已经离线，它的接口也往往能
	// 打开（读到的是 GATT 缓存），真正写帧时才超时，于是永远轮不到后面那台
	// 能用的。这里把所有匹配的设备按优先级排好，逐个试到握手成功为止。
	cands := matchDevices(devs, match, c.cfg.DeviceName)
	if len(cands) == 0 {
		err := fmt.Errorf("没找到匹配 %q 的设备（共发现 %d 个接口）", match, len(devs))
		c.fail(err.Error())
		return err
	}
	c.mu.Lock()
	lastGood := c.lastGood
	c.mu.Unlock()
	if lastGood != "" {
		for i := range cands {
			if strings.EqualFold(cands[i].Address, lastGood) {
				cands[0], cands[i] = cands[i], cands[0]
				break
			}
		}
	}

	var lastErr error
	for ci := range cands {
		dev := &cands[ci]

		// 打开"服务节点"接口（见 ble_windows.go 里 ServicePaths 的说明）。
		// 只开总接口的话，枚举能成但读写全是 ERROR_INVALID_FUNCTION。
		paths, perr := ServicePaths(dev.Address, dev.Path)
		if perr != nil || len(paths) == 0 {
			c.mu.Lock()
			c.addLog("ERR", dev.Name, "枚举服务节点失败，退回总接口: "+errString(perr))
			c.mu.Unlock()
			paths = []string{dev.Path}
		}

		for _, path := range paths {
			c.mu.Lock()
			c.addLog("SYS", dev.Name, "打开 "+path)
			c.mu.Unlock()
			opened, err := Open(path, c.cfg.WriteCharUUID, c.cfg.NotifyCharUUID, c.cfg.WriteWithoutResponse)
			if err != nil {
				lastErr = err
				c.mu.Lock()
				c.addLog("ERR", "", "该接口不可用: "+err.Error())
				c.mu.Unlock()
				continue
			}
			if opened.Address == "" {
				opened.Address = dev.Address
			}
			// 能打开不代表设备在线：Windows 会从缓存里返回离线的 GATT 树，
			// 直到第一次写入才超时。startSession 的握手会验证这一点；失败就
			// 关闭这个接口，继续试下一个同名设备，而不是一直卡在第一条配对。
			if err := c.startSession(opened, "已连接"); err != nil {
				lastErr = err
				_ = opened.Close()

				c.mu.Lock()
				want := c.wantConnected
				c.mu.Unlock()
				if !want {
					return errLinkClosed
				}
				continue
			}

			c.mu.Lock()
			c.lastGood = opened.Address
			statePath := c.statePath
			c.addLog("SYS", opened.Address, fmt.Sprintf("已连接 %s 写=%s 通知=%s", dev.Name, opened.WriteUUID(), opened.NotifyUUID()))
			c.mu.Unlock()
			if statePath != "" {
				// 记住这台能用的设备：下次启动/重连先试它，不必再等离线旧配对超时。
				_ = os.WriteFile(lastDevicePath(statePath), []byte(opened.Address+"\n"), 0o644)
			}
			return nil
		}
		if ci+1 < len(cands) {
			c.mu.Lock()
			c.addLog("SYS", dev.Name, "该设备不可用，尝试下一个同名设备")
			c.mu.Unlock()
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用的 GATT 接口")
	}
	c.fail("连接失败: " + lastErr.Error())
	return lastErr
}

// 先读设备建立基线。只有首次连接可恢复磁盘设置，重连时尊重断开期间的实体换档。
func (c *Controller) startSession(lk link, status string) error {
	c.setMu.Lock()
	defer c.setMu.Unlock()
	c.mu.Lock()
	if !c.wantConnected {
		c.mu.Unlock()
		_ = lk.Close()
		return errLinkClosed
	}
	done := make(chan struct{})
	c.lk, c.stopCh, c.status = lk, done, status
	c.lastErr, c.sendFails, c.configFails = "", 0, 0
	c.setFails = 0
	c.lastSet = Frame{}
	saved, restore := c.settings, c.restored && c.baseFrame[0] == 0
	c.addLog("SYS", "", status)
	c.mu.Unlock()
	go c.readLoop(lk, done)
	if err := c.send(lk, InfoQuery(), "握手 03/22"); err != nil {
		c.dropLink(lk, err.Error())
		return err
	}
	select {
	case <-done:
		return errLinkClosed
	case <-time.After(150 * time.Millisecond):
	}
	if !c.syncDeviceLocked(lk) {
		err := fmt.Errorf("无法确认设备初始档位")
		c.dropLink(lk, err.Error())
		return err
	}
	c.mu.Lock()
	base := c.baseFrame
	if !restore {
		saved = c.settings
	}
	// 自动模式不恢复历史档位，等温控或负载策略给出新目标。
	if saved.FanAI {
		saved.Speed = c.settings.Speed
	}
	c.mu.Unlock()
	if (restore || base[5+offFanMode] != c.cfg.FanModeFixed) && c.syncDeviceLocked(lk) {
		c.mu.Lock()
		unchanged := c.lk == lk && c.baseFrame == base && c.settings.FanAI == saved.FanAI
		c.mu.Unlock()
		if unchanged {
			frame := c.buildFrame(saved)
			if frame != base {
				if err := c.writeConfig(lk, frame, "恢复设置 06/0f"); err != nil {
					c.dropLink(lk, err.Error())
					return err
				}
			}
			c.mu.Lock()
			if c.lk == lk {
				c.settings = saved
			}
			c.mu.Unlock()
		}
	}
	go c.loop(lk, done)
	return nil
}

func shortAddr(a string) string { return strings.ReplaceAll(a, ":", "") }

// matchDevices 返回所有匹配的设备，按匹配强度排序：地址 > 名称完全相等 >
// 名称子串。与旧行为一致：系统里只有一个接口且没有匹配时，就用它。
// 多个同名设备会全部返回，由调用方逐个尝试，而不是只看第一个。
func matchDevices(devs []DeviceInfo, match, cfgName string) []DeviceInfo {
	want := strings.ToLower(strings.TrimSpace(match))
	if want == "" {
		want = strings.ToLower(strings.TrimSpace(cfgName))
	}

	type ranked struct {
		dev  DeviceInfo
		rank int
	}
	var found []ranked
	for _, d := range devs {
		rank := -1
		switch {
		case want != "" && (strings.EqualFold(shortAddr(d.Address), want) || strings.EqualFold(d.Address, want)):
			rank = 0
		case want != "" && strings.EqualFold(d.Name, want):
			rank = 1
		case want != "" && strings.Contains(strings.ToLower(d.Name), want):
			rank = 2
		}
		if rank >= 0 {
			found = append(found, ranked{d, rank})
		}
	}
	if len(found) == 0 {
		if len(devs) == 1 {
			return append([]DeviceInfo(nil), devs...)
		}
		return nil
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].rank < found[j].rank })
	out := make([]DeviceInfo, len(found))
	for i := range found {
		out[i] = found[i].dev
	}
	return out
}

func (c *Controller) fail(msg string) {
	c.mu.Lock()
	c.status = "未连接"
	changed := msg != c.lastErr
	c.lastErr = msg
	if changed {
		c.addLog("ERR", "", msg)
	}
	c.mu.Unlock()
}

// Disconnect 断开。
func (c *Controller) Disconnect() {
	c.mu.Lock()
	lk := c.lk
	c.lk = nil
	c.status = "未连接"
	c.rpm = 0
	c.wantConnected = false
	c.lastErr = ""
	if c.stopCh != nil {
		close(c.stopCh)
		c.stopCh = nil
	}
	c.addLog("SYS", "", "断开连接")
	c.mu.Unlock()
	if lk != nil {
		lk.Close()
	}
}

// send 发一帧并记录日志。
func (c *Controller) send(lk link, f Frame, note string) error {
	c.mu.Lock()
	current := c.lk == lk && lk != nil
	c.mu.Unlock()
	if !current {
		return errLinkClosed
	}
	if err := lk.Write(f[:]); err != nil {
		c.mu.Lock()
		if c.lk != lk {
			c.mu.Unlock()
			return errLinkClosed
		}
		c.sendFails++
		fails := c.sendFails
		if f[1] == cmdSet {
			c.setFails++
			fails = max(fails, c.setFails)
		}
		c.lastErr = err.Error()
		c.addLog("ERR", f.Hex(), note+" 失败: "+err.Error())
		c.mu.Unlock()
		if fails >= 3 {
			// 连续写失败基本就是设备关机/走远了，主动断开让自动重连接手
			c.dropLink(lk, "连续 3 次写入失败，判定链路已断开")
		}
		return err
	}
	c.mu.Lock()
	if c.lk != lk {
		c.mu.Unlock()
		return errLinkClosed
	}
	c.sendFails = 0
	if f[1] == cmdSet {
		c.setFails = 0
	}
	if f[1] != cmdRead {
		c.addLog("TX", f.Hex(), note)
	}
	c.mu.Unlock()
	return nil
}

// dropLink 是「被动断开」：清掉链路但保留连接意图，交给 retryLoop 重连。
func (c *Controller) dropLink(lk link, reason string) {
	c.mu.Lock()
	if c.lk != lk {
		c.mu.Unlock()
		return
	}
	c.lk = nil
	c.rpm = 0
	c.sendFails = 0
	c.status = "连接已断开"
	c.addLog("ERR", "", reason)
	if c.stopCh != nil {
		close(c.stopCh)
		c.stopCh = nil
	}
	c.mu.Unlock()
	_ = lk.Close()
}

// retryLoop 在「想连但没连上」时每 5 秒自动重试一次。
// 开机时散热器还没上电、或者中途关机再开，都不用手动点「连接」。
func (c *Controller) retryLoop() {
	for {
		time.Sleep(5 * time.Second)
		c.mu.Lock()
		need := c.wantConnected && c.lk == nil && !c.connecting && !c.sim
		match := c.match
		if need {
			c.quiet = true // 重试过程不刷屏
		}
		c.mu.Unlock()
		if !need {
			continue
		}

		err := c.Connect(match)

		c.mu.Lock()
		c.quiet = false
		if err == nil {
			c.addLog("SYS", "", "自动重连成功")
		}
		c.mu.Unlock()
	}
}

// 每个连接只有一个通知消费者。旧会话不能向新会话投递配置回包。
func (c *Controller) readLoop(lk link, done <-chan struct{}) {
	for {
		select {
		case b, ok := <-lk.Notifications():
			if !ok {
				c.dropLink(lk, "通知通道已关闭")
				return
			}
			c.mu.Lock()
			if c.lk != lk || c.stopCh != done {
				c.mu.Unlock()
				return
			}
			// 高频读档不挤掉用户操作日志。
			if c.waiter == nil || !c.waiter.accept(b) {
				if st, ok := ParseStatus(b); ok && st.Valid {
					c.rpm = st.RPM
					c.addLog("RX", hexSpaced(b), fmt.Sprintf("状态 rpm=%d", st.RPM))
				} else {
					c.addLog("RX", hexSpaced(b), "通知")
				}
			}
			c.mu.Unlock()
		case <-done:
			return
		}
	}
}

// indexOf 返回 v 在 xs 里的下标，找不到返回 -1。
func indexOf(xs []int, v byte) int {
	for i, x := range xs {
		if byte(x) == v {
			return i
		}
	}
	return -1
}

// loop 负责轮询与周期重发。
func (c *Controller) loop(lk link, done <-chan struct{}) {
	poll := time.NewTicker(time.Duration(c.cfg.PollMS) * time.Millisecond)
	defer poll.Stop()

	var reapply *time.Ticker
	var reapplyC <-chan time.Time
	if c.cfg.ReapplyMS > 0 {
		reapply = time.NewTicker(time.Duration(c.cfg.ReapplyMS) * time.Millisecond)
		defer reapply.Stop()
		reapplyC = reapply.C
	}
	nextAuto := time.Now().Add(autoInterval)
	keys := time.NewTicker(f9ButtonPoll)
	defer keys.Stop()
	_ = cpuLoad()
	for {
		select {
		case <-done:
			return
		case <-poll.C:
			c.setMu.Lock()
			_ = c.send(lk, StatusPoll(), "状态轮询 1a/06")
			c.setMu.Unlock()
		case <-reapplyC:
			c.reapply(lk)
		case now := <-keys.C:
			if now.Before(nextAuto) {
				c.pollButtons(lk)
				continue
			}
			nextAuto = nextAuto.Add(autoInterval)
			if !nextAuto.After(now) {
				nextAuto = now.Add(autoInterval)
			}
			c.autoStep(lk)
		}
	}
}

const (
	autoSamples  = 3 // 自动模式求均值的拍数
	autoInterval = 2 * time.Second
)

// 上行/下行阈值（回差），避免负载在边界上抖动时档位来回跳。
var (
	gearUp   = [3]int{35, 55, 80} // 0→1, 1→2, 2→3
	gearDown = [3]int{25, 45, 70} // 1→0, 2→1, 3→2
)

// stepGear 根据平滑后的负载决定下一个档位（一次只走一档）。
//
// 未开启温控或没有可用温度时，按 CPU 占用率近似。
func stepGear(cur, pct int) int {
	if cur < 3 && pct >= gearUp[cur] {
		return cur + 1
	}
	if cur > 0 && pct <= gearDown[cur-1] {
		return cur - 1
	}
	return cur
}

// autoGear 只记录当前连接、本次自动模式的样本。
type autoGear struct {
	history      []int
	pendingDelta int
	temp         thermalReading
	policy       thermalPolicy
}

func (a *autoGear) next(cur, pct int, r thermalReading, now time.Time) int {
	v := DefaultFanCurve()
	v.Enabled = true
	return a.nextWithCurve(cur, pct, r, now, v)
}

func (a *autoGear) nextWithCurve(cur, pct int, r thermalReading, now time.Time, curve FanCurve) int {
	if !curve.Enabled {
		r = thermalReading{}
	}
	// 数据源发生切换时丢弃上一个策略的均值和待确认档位。
	haveTemp := r.CPU > 0 || r.GPU > 0
	hadTemp := a.temp.CPU > 0 || a.temp.GPU > 0
	if haveTemp != hadTemp {
		*a = autoGear{}
	}
	a.temp = r
	// 只有 GPU 温度时，CPU 使用负载兜底，GPU 高温保护仍有效。
	if haveTemp {
		return a.policy.nextCurve(cur, r.CPU, r.GPU, pct, now, curve)
	}
	a.history = append(a.history, pct)
	if len(a.history) > autoSamples {
		a.history = a.history[len(a.history)-autoSamples:]
	}
	sum := 0
	for _, v := range a.history {
		sum += v
	}
	want := stepGear(cur, sum/len(a.history))
	// 占用率模式仍需连续两拍同向才切档。
	if delta := want - cur; delta == 0 || delta != a.pendingDelta {
		a.pendingDelta = delta
		return cur
	}
	a.pendingDelta = 0
	return want
}

// autoStep 在「自动」模式下采样，必要时换档并下发。
func (c *Controller) autoStep(lk link) {
	c.setMu.Lock()
	defer c.setMu.Unlock()
	c.mu.Lock()
	if c.lk != lk {
		c.mu.Unlock()
		return
	}
	useTemperature := c.settings.FanAI && c.curve.Enabled && !c.sim
	c.mu.Unlock()
	var r thermalReading
	if useTemperature {
		r = c.latestTemperatures(tempMaxAge)
	}
	c.applyReadingLocked(lk, r)
}

func (c *Controller) applyReadingLocked(lk link, r thermalReading) {
	if !c.syncDeviceLocked(lk) {
		return
	}
	c.mu.Lock()
	if c.lk != lk || !c.settings.FanAI {
		c.mu.Unlock()
		return
	}
	if !c.curve.Enabled {
		r = thermalReading{}
	}
	pct := cpuLoad()
	want := c.auto.nextWithCurve(c.settings.Speed, pct, r, time.Now(), c.curve)
	if want == c.settings.Speed {
		c.mu.Unlock()
		return
	}
	source := r.label()
	if r.CPU == 0 && r.GPU > 0 {
		source = fmt.Sprintf("CPU %d%%  GPU %d°C", pct, r.GPU)
	} else if source == "" {
		source = fmt.Sprintf("负载 %d%%（%d 拍均值）", pct, len(c.auto.history))
	}
	cur, curve := c.settings.Speed, c.curve
	c.mu.Unlock()

	// 计算到写入之间也可能按键，发出设置前最后读一次。
	if !c.syncDeviceLocked(lk) {
		return
	}
	c.mu.Lock()
	if c.lk != lk || !c.settings.FanAI || c.settings.Speed != cur || c.curve != curve {
		c.mu.Unlock()
		return
	}
	f := c.baseFrame
	f[5+offFanMode] = c.cfg.FanModeFixed
	f[5+offSpeed] = byte(c.cfg.Speeds[want])
	c.mu.Unlock()
	if err := c.writeConfig(lk, f, fmt.Sprintf("自动 %s → 档位 %d", source, want)); err != nil {
		return
	}
	c.mu.Lock()
	if c.lk == lk {
		c.settings.Speed = want
	}
	c.mu.Unlock()
}

func (c *Controller) Apply(p Settings) error {
	return c.editSettings(func(s *Settings) { *s = p })
}

// GUI 提交操作而非旧快照，排队的灯光操作不能把手动意图改回自动。
func (c *Controller) editSettings(edit func(*Settings)) error {
	c.setMu.Lock()
	defer c.setMu.Unlock()
	c.mu.Lock()
	lk := c.lk
	prev := c.settings
	c.mu.Unlock()
	if lk == nil {
		return errLinkClosed
	}
	p := prev
	p.Colors = slices.Clone(p.Colors)
	edit(&p)
	if settingsEqual(prev, p) {
		return nil
	}
	mode := p.LightMode != prev.LightMode
	brightness := p.Brightness != prev.Brightness
	color := p.ColorSel != prev.ColorSel || !slices.Equal(p.Colors, prev.Colors)
	light := mode || brightness || color
	if !light && !prev.FanAI && p.FanAI {
		var read func() (int, int)
		if !c.sim {
			read = func() (int, int) {
				r := c.sampleTemperatures()
				return r.CPU, r.GPU
			}
		}
		return c.resumeAutoLocked(lk, read)
	}
	if light && !c.syncDeviceLocked(lk) {
		return fmt.Errorf("未确认设备档位，未更改设置")
	}
	c.mu.Lock()
	if c.lk != lk {
		c.mu.Unlock()
		return errLinkClosed
	}
	if light {
		p.FanAI, p.Speed = c.settings.FanAI, c.settings.Speed
		if !mode {
			p.LightMode = c.settings.LightMode
		}
		if !brightness {
			p.Brightness = c.settings.Brightness
		}
		if !color {
			p.Colors, p.ColorSel = c.settings.Colors, c.settings.ColorSel
		}
	}
	if p.FanAI {
		p.Speed = c.settings.Speed
	} else if c.settings.FanAI {
		// 用户已明确要求停止自动调速。即使新档位的回显丢失，也保留
		// 手动模式，实际档位在收到回显或重连读回后更新。
		c.settings.FanAI = false
		c.resetFanPolicyLocked()
		c.lastSet = Frame{}
		_ = c.persistLocked()
	}
	write := light || p.Speed != c.settings.Speed
	c.mu.Unlock()
	if write {
		if err := c.writeConfig(lk, c.buildFrame(p), "设置 06/0f"); err != nil {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lk != lk {
		return errLinkClosed
	}
	if c.settings.FanAI != p.FanAI || c.settings.Speed != p.Speed {
		c.resetFanPolicyLocked()
	}
	c.settings = p
	return c.persistLocked()
}

func (c *Controller) buildFrame(p Settings) Frame {
	// 官方帧里 data[0] 恒为 0；「AI」并不是它的一个取值（实测 data[0]=1 只会
	// 把档位锁死），真正的 AI 是官方 App 自己按温度不停改档位再发帧。
	fanMode := c.cfg.FanModeFixed
	speedIdx := clamp(p.Speed, 0, len(c.cfg.Speeds)-1)
	lightIdx := clamp(p.LightMode, 0, len(c.cfg.LightModes)-1)

	r, g, b := byte(255), byte(255), byte(255)
	if len(p.Colors) > 0 {
		idx := clamp(p.ColorSel, 0, len(p.Colors)-1)
		r, g, b = parseHexColor(p.Colors[idx])
	}
	mode := byte(c.cfg.LightModes[lightIdx])
	return BuildSet(SetParams{
		LightMode:  mode,
		Brightness: byte(clamp(p.Brightness, 0, 9)),
		Speed:      byte(c.cfg.Speeds[speedIdx]),
		R:          r,
		G:          g,
		B:          b,
		MultiColor: MultiColorFor(mode),
		FanMode:    fanMode,
	}, c.cfg)
}

// SendRaw 发一帧原始十六进制（调试用）。
func (c *Controller) SendRaw(s string) error {
	c.setMu.Lock()
	defer c.setMu.Unlock()
	c.mu.Lock()
	lk := c.lk
	c.mu.Unlock()
	if lk == nil {
		return fmt.Errorf("未连接设备")
	}
	clean := strings.NewReplacer(" ", "", "\t", "", "0x", "", ",", "", "\r", "", "\n", "").Replace(s)
	b, err := hex.DecodeString(clean)
	if err != nil {
		return fmt.Errorf("十六进制格式错误: %v", err)
	}
	if len(b) == 0 || len(b) > 20 {
		return fmt.Errorf("长度必须是 1..20 字节，当前 %d", len(b))
	}
	frame := NewFrame(0, 0, 0, nil)
	if b[0] == frameHdr && len(b) >= 3 {
		copy(frame[:], b)
	} else {
		frame = NewFrame(b[0], b[1], 0, b[2:])
	}
	return c.send(lk, frame, "手动发送")
}

func clamp(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func parseHexColor(s string) (byte, byte, byte) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) != 6 {
		return 255, 255, 255
	}
	v, err := hex.DecodeString(s)
	if err != nil || len(v) != 3 {
		return 255, 255, 255
	}
	return v[0], v[1], v[2]
}

// lastDevicePath 返回"上次握手成功的设备地址"的记录文件路径，与状态文件同目录。
func lastDevicePath(statePath string) string {
	return filepath.Join(filepath.Dir(statePath), "last-device.txt")
}

// SetStatePath 指定设置持久化文件的位置（空字符串表示不保存）。
func (c *Controller) SetStatePath(p string) {
	c.mu.Lock()
	c.statePath = p
	c.lastSaved = c.settings
	c.mu.Unlock()
	if p == "" {
		return
	}
	raw, err := os.ReadFile(lastDevicePath(p))
	if err != nil {
		return
	}
	if addr := strings.TrimSpace(string(raw)); addr != "" {
		c.mu.Lock()
		c.lastGood = addr
		c.mu.Unlock()
	}
}
