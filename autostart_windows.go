//go:build windows

package main

// 在当前用户登录时以托盘模式启动。仅管理本程序完整命令行对应的值。

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"unsafe"
)

var (
	procRegCreateKeyExW = modAdvapi32.NewProc("RegCreateKeyExW")
	procRegSetValueExW  = modAdvapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW = modAdvapi32.NewProc("RegDeleteValueW")
)

const (
	runKeyPath   = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName = "fanf9ctl"
)

type runEntry struct {
	path, name *uint16
	command    []uint16
}

func currentRunEntry() (runEntry, error) {
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) {
		return runEntry{}, fmt.Errorf("无法获取当前程序的完整路径")
	}
	cmd, err := syscall.UTF16FromString(`"` + exe + `" -tray`)
	if err != nil {
		return runEntry{}, fmt.Errorf("启动命令无效：%w", err)
	}
	path, _ := syscall.UTF16PtrFromString(runKeyPath)
	name, _ := syscall.UTF16PtrFromString(runValueName)
	return runEntry{path, name, cmd}, nil
}

func readAutostart() (bool, error) {
	entry, err := currentRunEntry()
	if err != nil {
		return false, err
	}
	return entry.read()
}

func setAutostart(on bool) error {
	entry, err := currentRunEntry()
	if err != nil {
		return err
	}
	return entry.set(on)
}

// 读取和关闭都不创建注册表键。键不存在时返回空句柄。
func (e runEntry) open(access uint32, create bool) (syscall.Handle, error) {
	var h syscall.Handle
	err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, e.path, 0, access, &h)
	if err == syscall.ERROR_FILE_NOT_FOUND || err == syscall.ERROR_PATH_NOT_FOUND {
		if !create {
			return 0, nil
		}
		r, _, _ := procRegCreateKeyExW.Call(syscall.HKEY_CURRENT_USER, uintptr(unsafe.Pointer(e.path)),
			0, 0, 0, uintptr(access), 0, uintptr(unsafe.Pointer(&h)), 0)
		if r != 0 {
			return 0, fmt.Errorf("创建启动项注册表键失败：%w", syscall.Errno(r))
		}
		return h, nil
	}
	if err != nil {
		return 0, fmt.Errorf("打开启动项注册表键失败：%w", err)
	}
	return h, nil
}

func (e runEntry) read() (bool, error) {
	h, err := e.open(syscall.KEY_QUERY_VALUE, false)
	if err != nil || h == 0 {
		return false, err
	}
	defer syscall.RegCloseKey(h)
	return e.matches(h)
}

func (e runEntry) matches(h syscall.Handle) (bool, error) {
	// 按原始 UTF-16（含结尾的 NUL）严格匹配，防止截断后误认带额外数据的值。
	buf := make([]uint16, len(e.command))
	size := uint32(2 * len(buf))
	var typ uint32
	err := syscall.RegQueryValueEx(h, e.name, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size)
	if err == syscall.ERROR_FILE_NOT_FOUND {
		return false, nil
	}
	if err != nil && err != syscall.ERROR_MORE_DATA {
		return false, fmt.Errorf("读取启动项失败：%w", err)
	}
	if err != nil || typ != syscall.REG_SZ || size != uint32(2*len(e.command)) || !slices.Equal(buf, e.command) {
		return false, fmt.Errorf("已有同名启动项 %s，路径、参数或类型不匹配，请先检查原启动项", runValueName)
	}
	return true, nil
}

func (e runEntry) set(on bool) error {
	// Windows limits Run commands to 260 characters, even for long-path aware apps.
	if on && len(e.command)-1 > 260 {
		return fmt.Errorf("启动命令超过 260 个字符，请将程序移到较短的路径后再试")
	}
	if active, err := e.read(); err != nil || active == on {
		return err
	}
	h, err := e.open(syscall.KEY_QUERY_VALUE|syscall.KEY_SET_VALUE, on)
	if err != nil || h == 0 {
		return err
	}
	defer syscall.RegCloseKey(h)
	// 取得写权限后再次核对，避免覆盖或删除另一份程序刚设置的值。
	if active, err := e.matches(h); err != nil || active == on {
		return err
	}
	if on {
		r, _, _ := procRegSetValueExW.Call(uintptr(h), uintptr(unsafe.Pointer(e.name)), 0, syscall.REG_SZ,
			uintptr(unsafe.Pointer(&e.command[0])), uintptr(2*len(e.command)))
		if r != 0 {
			return fmt.Errorf("写入启动项失败：%w", syscall.Errno(r))
		}
	} else {
		r, _, _ := procRegDeleteValueW.Call(uintptr(h), uintptr(unsafe.Pointer(e.name)))
		if r != 0 && syscall.Errno(r) != syscall.ERROR_FILE_NOT_FOUND {
			return fmt.Errorf("删除启动项失败：%w", syscall.Errno(r))
		}
	}
	active, err := e.matches(h)
	if err != nil {
		return err
	}
	if active != on {
		return fmt.Errorf("启动项保存后状态不符，请重试")
	}
	return nil
}
