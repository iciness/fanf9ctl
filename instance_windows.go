//go:build windows

package main

import (
	"syscall"
	"time"
	"unsafe"
)

const controllerWindowClass = "FanF9CtlNativeUI"

// Windows releases the handle when the process exits.
func alreadyRunning(trayOnly bool) bool {
	name, _ := syscall.UTF16PtrFromString("Local\\F9ThermalControllerSingleUser")
	h, _, e := syscall.NewLazyDLL("kernel32.dll").NewProc("CreateMutexW").Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		showFatal("无法检查已有实例，已取消连接。")
		return true
	}
	if e != syscall.ERROR_ALREADY_EXISTS {
		return false
	}
	syscall.CloseHandle(syscall.Handle(h))
	// A delayed login launch should not reveal a running tray window.
	if trayOnly {
		return true
	}
	class, _ := syscall.UTF16PtrFromString(controllerWindowClass)
	// The login process may still be creating its window.
	findWindow := modUser32Gui.NewProc("FindWindowW")
	for i := 0; i < 20; i++ {
		hwnd, _, _ := findWindow.Call(uintptr(unsafe.Pointer(class)), 0)
		if hwnd != 0 {
			pShowWindow.Call(hwnd, 9)
			pShowWindow.Call(hwnd, swShow)
			pSetForegroundWindow.Call(hwnd)
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return true
}
