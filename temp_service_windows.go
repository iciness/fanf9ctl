//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	tempServiceName        = "fanf9ctl-sensors"
	tempServiceDisplayName = "FanF9 temperature sensor helper"
	tempServiceDirName     = "fanf9ctl-sensors"
)

const (
	serviceWin32OwnProcess    = 0x00000010
	serviceAutoStart          = 0x00000002
	serviceErrorNormal        = 0x00000001
	serviceAllAccess          = 0xF01FF
	scManagerAllAccess        = 0xF003F
	scManagerConnect          = 0x0001
	serviceQueryStatus        = 0x0004
	serviceStart              = 0x0010
	serviceStop               = 0x0020
	serviceControlStop        = 0x00000001
	serviceControlInterrogate = 0x00000004
	serviceControlShutdown    = 0x00000005
	serviceStopped            = 0x00000001
	serviceStartPending       = 0x00000002
	serviceStopPending        = 0x00000003
	serviceRunning            = 0x00000004
	serviceContinuePending    = 0x00000005
	servicePausePending       = 0x00000006
	servicePaused             = 0x00000007
	serviceAcceptStop         = 0x00000001
	serviceAcceptShutdown     = 0x00000004
	serviceNoChange           = 0xFFFFFFFF
	errServiceDoesNotExist    = syscall.Errno(1060)
	errServiceAlreadyRunning  = syscall.Errno(1056)
	errServiceNotActive       = syscall.Errno(1062)
	errServiceExists          = syscall.Errno(1073)
)

type serviceTableEntry struct {
	name *uint16
	proc uintptr
}

type serviceStatus struct {
	serviceType      uint32
	currentState     uint32
	controlsAccepted uint32
	win32ExitCode    uint32
	specificExitCode uint32
	checkPoint       uint32
	waitHint         uint32
}

// tempServiceInfo 是设置页显示的温度服务状态。
type tempServiceInfo struct {
	Installed bool
	Running   bool
	State     string
	Err       string
	Version   string
}

var (
	advapiTemp                        = syscall.NewLazyDLL("advapi32.dll")
	procStartServiceCtrlDispatcherW   = advapiTemp.NewProc("StartServiceCtrlDispatcherW")
	procRegisterServiceCtrlHandlerExW = advapiTemp.NewProc("RegisterServiceCtrlHandlerExW")
	procSetServiceStatus              = advapiTemp.NewProc("SetServiceStatus")
	procOpenSCManagerW                = advapiTemp.NewProc("OpenSCManagerW")
	procCreateServiceW                = advapiTemp.NewProc("CreateServiceW")
	procOpenServiceW                  = advapiTemp.NewProc("OpenServiceW")
	procStartServiceW                 = advapiTemp.NewProc("StartServiceW")
	procControlService                = advapiTemp.NewProc("ControlService")
	procDeleteService                 = advapiTemp.NewProc("DeleteService")
	procCloseServiceHandle            = advapiTemp.NewProc("CloseServiceHandle")
	procQueryServiceStatus            = advapiTemp.NewProc("QueryServiceStatus")
	procChangeServiceConfigW          = advapiTemp.NewProc("ChangeServiceConfigW")
	procShellExecuteW                 = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")
)

var (
	tempServiceMainCb       uintptr
	tempServiceHandlerCb    uintptr
	tempServiceStop         uint32
	tempServiceStatusHandle uintptr
)

func isErrno(err error, code syscall.Errno) bool {
	e, ok := err.(syscall.Errno)
	return ok && e == code
}

func setTempServiceStatus(h uintptr, st *serviceStatus) {
	procSetServiceStatus.Call(h, uintptr(unsafe.Pointer(st)))
}

func runTempService() error {
	name, err := syscall.UTF16PtrFromString(tempServiceName)
	if err != nil {
		return err
	}
	tempServiceMainCb = syscall.NewCallback(tempServiceMain)
	tempServiceHandlerCb = syscall.NewCallback(tempServiceHandler)
	table := [2]serviceTableEntry{{name: name, proc: tempServiceMainCb}}
	r, _, e := procStartServiceCtrlDispatcherW.Call(uintptr(unsafe.Pointer(&table[0])))
	runtime.KeepAlive(name)
	runtime.KeepAlive(table)
	if r == 0 {
		return fmt.Errorf("连接 Windows 服务控制器失败: %v", e)
	}
	return nil
}

func tempServiceMain(argc, argv uintptr) uintptr {
	atomic.StoreUint32(&tempServiceStop, 0)
	name, _ := syscall.UTF16PtrFromString(tempServiceName)
	h, _, _ := procRegisterServiceCtrlHandlerExW.Call(uintptr(unsafe.Pointer(name)), tempServiceHandlerCb, 0)
	if h == 0 {
		return 0
	}
	atomic.StoreUintptr(&tempServiceStatusHandle, h)
	st := serviceStatus{serviceType: serviceWin32OwnProcess, currentState: serviceRunning, controlsAccepted: serviceAcceptStop | serviceAcceptShutdown, waitHint: 5000}
	setTempServiceStatus(h, &st)
	runTempServiceLoop()
	st = serviceStatus{serviceType: serviceWin32OwnProcess, currentState: serviceStopped}
	setTempServiceStatus(h, &st)
	return 0
}

func tempServiceHandler(control, eventType, eventData, context uintptr) uintptr {
	switch control {
	case serviceControlStop, serviceControlShutdown:
		atomic.StoreUint32(&tempServiceStop, 1)
		if h := atomic.LoadUintptr(&tempServiceStatusHandle); h != 0 {
			st := serviceStatus{serviceType: serviceWin32OwnProcess, currentState: serviceStopPending, controlsAccepted: serviceAcceptStop, checkPoint: 1, waitHint: 5000}
			setTempServiceStatus(h, &st)
		}
	case serviceControlInterrogate:
		// 服务状态无需改变
	}
	return 0
}

func runTempServiceLoop() {
	var reader *pawnCPUReader
	var nextTry time.Time
	writer, _ := openTempSharedWriter(tempSampleMappingName)
	if writer != nil {
		defer writer.close()
	}
	for atomic.LoadUint32(&tempServiceStop) == 0 {
		if reader == nil && !time.Now().Before(nextTry) {
			reader, _ = newPawnCPUReader()
			if reader == nil {
				nextTry = time.Now().Add(5 * time.Second)
			}
		}
		if reader != nil {
			if cpu := reader.Read(); cpu > 0 {
				now := time.Now()
				if writer != nil {
					writer.publish(cpu, now)
				} else {
					// 共享内存创建失败时保留旧版文件通道，避免普通权限界面完全读不到温度。
					_ = writeCPUTempSample(cpuTempSamplePath(), cpuTempSample{
						CPU: cpu, Updated: now.Unix(), Source: "PawnIO", Version: version,
					})
				}
			}
		}
		for i := 0; i < 10 && atomic.LoadUint32(&tempServiceStop) == 0; i++ {
			time.Sleep(100 * time.Millisecond)
		}
	}
}

func programFilesDir() string {
	if p := os.Getenv("ProgramFiles"); p != "" {
		return p
	}
	return `C:\Program Files`
}

func tempServiceExePath() string {
	return filepath.Join(programFilesDir(), tempServiceDirName, "fanf9ctl.exe")
}

func tempServiceVersionPath() string {
	return filepath.Join(filepath.Dir(tempServiceExePath()), "version.txt")
}

func openTempSCManager() (uintptr, error) {
	h, _, e := procOpenSCManagerW.Call(0, 0, scManagerAllAccess)
	if h == 0 {
		return 0, fmt.Errorf("打开服务管理器失败: %w", e)
	}
	return h, nil
}

func openTempService(scm uintptr, access uint32) (uintptr, error) {
	name, err := syscall.UTF16PtrFromString(tempServiceName)
	if err != nil {
		return 0, err
	}
	h, _, e := procOpenServiceW.Call(scm, uintptr(unsafe.Pointer(name)), uintptr(access))
	if h == 0 {
		return 0, e
	}
	return h, nil
}

func waitTempServiceState(svc uintptr, want uint32, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		var st serviceStatus
		r, _, e := procQueryServiceStatus.Call(svc, uintptr(unsafe.Pointer(&st)))
		if r == 0 {
			return fmt.Errorf("查询服务状态失败: %w", e)
		}
		if st.currentState == want {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待服务状态超时（当前状态 %d，期望 %d）", st.currentState, want)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func copyExeFile(src, dst string) error {
	if filepath.Clean(src) == filepath.Clean(dst) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	if copyErr == nil {
		copyErr = out.Sync()
	}
	if closeErr := out.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = os.Remove(tmp)
		return copyErr
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func installTempService() error {
	if findPawnIOLib() == "" {
		return errors.New("未检测到 PawnIO（PawnIOLib.dll）。请先安装 PawnIO：https://pawnio.eu")
	}
	if v := currentCPUVendor(); v != "intel" && v != "amd" {
		return errors.New("当前 CPU 厂商不受 PawnIO 温度模块支持")
	}
	src, err := os.Executable()
	if err != nil {
		return err
	}
	target := tempServiceExePath()
	binPath := `"` + target + `" -temp-service`
	binPtr, _ := syscall.UTF16PtrFromString(binPath)
	displayPtr, _ := syscall.UTF16PtrFromString(tempServiceDisplayName)
	serviceNamePtr, _ := syscall.UTF16PtrFromString(tempServiceName)
	scm, err := openTempSCManager()
	if err != nil {
		return err
	}
	defer procCloseServiceHandle.Call(scm)

	svc, err := openTempService(scm, serviceAllAccess)
	existed := err == nil
	if err != nil && !isErrno(err, errServiceDoesNotExist) {
		return fmt.Errorf("打开已有温度服务失败: %w", err)
	}
	if existed {
		var st serviceStatus
		r, _, e := procControlService.Call(svc, serviceControlStop, uintptr(unsafe.Pointer(&st)))
		if r == 0 && !isErrno(e, errServiceNotActive) {
			procCloseServiceHandle.Call(svc)
			return fmt.Errorf("停止已有温度服务失败: %w", e)
		}
		if err := waitTempServiceState(svc, serviceStopped, 10*time.Second); err != nil && !isErrno(err, errServiceDoesNotExist) {
			procCloseServiceHandle.Call(svc)
			return fmt.Errorf("等待已有温度服务停止失败: %w", err)
		}
		time.Sleep(300 * time.Millisecond)
	}

	if err := copyExeFile(src, target); err != nil {
		if existed {
			procCloseServiceHandle.Call(svc)
		}
		return fmt.Errorf("复制温度服务程序失败: %w", err)
	}
	// 记录服务副本来自哪个版本，设置页据此提示是否需要更新。
	_ = os.WriteFile(tempServiceVersionPath(), []byte(version+"\n"), 0o644)

	if !existed {
		h, _, e := procCreateServiceW.Call(scm,
			uintptr(unsafe.Pointer(serviceNamePtr)), uintptr(unsafe.Pointer(displayPtr)),
			serviceAllAccess, serviceWin32OwnProcess, serviceAutoStart, serviceErrorNormal,
			uintptr(unsafe.Pointer(binPtr)), 0, 0, 0, 0, 0)
		if h == 0 {
			return fmt.Errorf("创建温度服务失败: %w", e)
		}
		svc = h
	} else {
		r, _, e := procChangeServiceConfigW.Call(svc, serviceNoChange, serviceAutoStart, serviceNoChange,
			uintptr(unsafe.Pointer(binPtr)), 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(displayPtr)))
		if r == 0 {
			procCloseServiceHandle.Call(svc)
			return fmt.Errorf("更新温度服务配置失败: %w", e)
		}
	}
	r, _, e := procStartServiceW.Call(svc, 0, 0)
	if r == 0 && !isErrno(e, errServiceAlreadyRunning) {
		procCloseServiceHandle.Call(svc)
		return fmt.Errorf("启动温度服务失败: %w", e)
	}
	err = waitTempServiceState(svc, serviceRunning, 10*time.Second)
	procCloseServiceHandle.Call(svc)
	if err != nil {
		return fmt.Errorf("温度服务未能进入运行状态: %w", err)
	}
	// 新服务通过共享内存发布温度，旧版的磁盘样本文件已不再需要。
	_ = os.Remove(cpuTempSamplePath())
	_ = os.Remove(cpuTempSamplePath() + ".tmp")
	return nil
}

func uninstallTempService() error {
	scm, err := openTempSCManager()
	if err != nil {
		return err
	}
	defer procCloseServiceHandle.Call(scm)
	svc, err := openTempService(scm, serviceAllAccess)
	if err != nil {
		if isErrno(err, errServiceDoesNotExist) {
			return nil
		}
		return fmt.Errorf("打开温度服务失败: %w", err)
	}
	var st serviceStatus
	r, _, e := procControlService.Call(svc, serviceControlStop, uintptr(unsafe.Pointer(&st)))
	if r == 0 && !isErrno(e, errServiceNotActive) {
		procCloseServiceHandle.Call(svc)
		return fmt.Errorf("停止温度服务失败: %w", e)
	}
	_ = waitTempServiceState(svc, serviceStopped, 10*time.Second)
	r, _, e = procDeleteService.Call(svc)
	procCloseServiceHandle.Call(svc)
	if r == 0 {
		return fmt.Errorf("删除温度服务失败: %w", e)
	}
	time.Sleep(500 * time.Millisecond)
	_ = os.RemoveAll(filepath.Dir(tempServiceExePath()))
	return nil
}

func installTempServiceCommand() {
	if err := installTempService(); err != nil {
		uiLog("安装 CPU 温度服务失败: %v", err)
		showFatal("安装 CPU 温度服务失败。\n" + err.Error())
		return
	}
	uiLog("CPU 温度服务已安装并启动")
}

func uninstallTempServiceCommand() {
	if err := uninstallTempService(); err != nil {
		uiLog("卸载 CPU 温度服务失败: %v", err)
		showFatal("卸载 CPU 温度服务失败。\n" + err.Error())
		return
	}
	uiLog("CPU 温度服务已停止并移除")
}

// queryNamedService 以最小权限查询指定 Windows 服务的状态。
func queryNamedService(name string) tempServiceInfo {
	scm, _, e := procOpenSCManagerW.Call(0, 0, scManagerConnect)
	if scm == 0 {
		return tempServiceInfo{State: "检测失败", Err: fmt.Sprintf("打开服务管理器失败: %v", e)}
	}
	defer procCloseServiceHandle.Call(scm)
	namePtr, _ := syscall.UTF16PtrFromString(name)
	svc, _, e := procOpenServiceW.Call(scm, uintptr(unsafe.Pointer(namePtr)), serviceQueryStatus)
	if svc == 0 {
		if isErrno(e, errServiceDoesNotExist) {
			return tempServiceInfo{State: "未安装"}
		}
		return tempServiceInfo{State: "检测失败", Err: fmt.Sprintf("打开服务失败: %v", e)}
	}
	defer procCloseServiceHandle.Call(svc)
	var st serviceStatus
	r, _, e := procQueryServiceStatus.Call(svc, uintptr(unsafe.Pointer(&st)))
	if r == 0 {
		return tempServiceInfo{State: "检测失败", Err: fmt.Sprintf("查询服务状态失败: %v", e)}
	}
	info := tempServiceInfo{Installed: true, Running: st.currentState == serviceRunning}
	switch st.currentState {
	case serviceStopped:
		info.State = "已停止"
	case serviceStartPending:
		info.State = "启动中"
	case serviceStopPending:
		info.State = "停止中"
	case serviceRunning:
		info.State = "运行中"
	case serviceContinuePending:
		info.State = "继续中"
	case servicePausePending:
		info.State = "暂停中"
	case servicePaused:
		info.State = "已暂停"
	default:
		info.State = fmt.Sprintf("状态 %d", st.currentState)
	}
	return info
}

func queryTempService() tempServiceInfo { return queryNamedService(tempServiceName) }

func queryPawnIOStatus() tempServiceInfo {
	info := queryNamedService("PawnIO")
	if info.Installed {
		info.Version = fileVersionString(findPawnIOLib())
	}
	return info
}

// launchTempServiceCommand 通过 UAC 启动同一 exe 的安装/卸载命令。
func launchTempServiceCommand(flag string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	op, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	args, _ := syscall.UTF16PtrFromString("-" + flag)
	dir, _ := syscall.UTF16PtrFromString(filepath.Dir(exe))
	r, _, _ := procShellExecuteW.Call(0, uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(args)), uintptr(unsafe.Pointer(dir)), 0)
	if r <= 32 {
		return fmt.Errorf("请求管理员权限失败（ShellExecuteW=%d）", r)
	}
	return nil
}

// launchTempServiceInstall 用于主界面“点击启用”提示：已经能直接读 PawnIO 时不必安装服务。
func launchTempServiceInstall() error {
	if directPawnIOCPU() > 0 {
		return nil
	}
	if findPawnIOLib() == "" {
		return errors.New("未安装 PawnIO（PawnIOLib.dll），无法读取 CPU 温度")
	}
	return launchTempServiceCommand("install-temp-service")
}
