//go:build windows

package main

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	temperatureKernel = syscall.NewLazyDLL("kernel32.dll")
	openSensorMap     = temperatureKernel.NewProc("OpenFileMappingW")
	copySensorBytes   = temperatureKernel.NewProc("RtlMoveMemory")
)

func copyMAHM(h syscall.Handle, dst []byte) bool {
	view, err := syscall.MapViewOfFile(h, syscall.FILE_MAP_READ, 0, 0, uintptr(len(dst)))
	if err != nil {
		return false
	}
	defer syscall.UnmapViewOfFile(view)
	copySensorBytes.Call(uintptr(unsafe.Pointer(&dst[0])), view, uintptr(len(dst)))
	return true
}

func afterburnerTemperatures() (cpu, gpu int) {
	name, _ := syscall.UTF16PtrFromString("MAHMSharedMemory")
	h, _, _ := openSensorMap.Call(syscall.FILE_MAP_READ, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return 0, 0
	}
	handle := syscall.Handle(h)
	defer syscall.CloseHandle(handle)
	var header [mahmHeaderSize]byte
	if !copyMAHM(handle, header[:]) {
		return 0, 0
	}
	now := time.Now().Unix()
	size := mahmSize(header[:], now)
	if size == 0 {
		return 0, 0
	}
	// 映射指定长度让 Windows 校验边界，按快照解析，避免持有过期的共享内存。
	b := make([]byte, size)
	if !copyMAHM(handle, b) {
		return 0, 0
	}
	return parseMAHM(b, now)
}
