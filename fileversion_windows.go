//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	versionDLL                  = syscall.NewLazyDLL("version.dll")
	procGetFileVersionInfoSizeW = versionDLL.NewProc("GetFileVersionInfoSizeW")
	procGetFileVersionInfoW     = versionDLL.NewProc("GetFileVersionInfoW")
	procVerQueryValueW          = versionDLL.NewProc("VerQueryValueW")
)

type vsFixedFileInfo struct {
	signature        uint32
	strucVersion     uint32
	fileVersionMS    uint32
	fileVersionLS    uint32
	productVersionMS uint32
	productVersionLS uint32
	fileFlagsMask    uint32
	fileFlags        uint32
	fileOS           uint32
	fileType         uint32
	fileSubtype      uint32
	fileDateMS       uint32
	fileDateLS       uint32
}

// fileVersionString 读取 PE 的 VS_FIXEDFILEINFO 文件版本，例如 PawnIO 的 2.2.0。
func fileVersionString(path string) string {
	if path == "" {
		return ""
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	var dummy uint32
	size, _, _ := procGetFileVersionInfoSizeW.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&dummy)))
	if size == 0 {
		return ""
	}
	buf := make([]byte, size)
	ok, _, _ := procGetFileVersionInfoW.Call(uintptr(unsafe.Pointer(p)), 0, size, uintptr(unsafe.Pointer(&buf[0])))
	if ok == 0 {
		return ""
	}
	sub, _ := syscall.UTF16PtrFromString(`\`)
	var ptr unsafe.Pointer
	var n uint32
	ok, _, _ = procVerQueryValueW.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(sub)),
		uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&n)))
	if ok == 0 || ptr == nil || n < 52 {
		return ""
	}
	ffi := (*vsFixedFileInfo)(ptr)
	parts := [4]uint32{ffi.fileVersionMS >> 16, ffi.fileVersionMS & 0xffff, ffi.fileVersionLS >> 16, ffi.fileVersionLS & 0xffff}
	if parts[3] == 0 {
		return fmt.Sprintf("%d.%d.%d", parts[0], parts[1], parts[2])
	}
	return fmt.Sprintf("%d.%d.%d.%d", parts[0], parts[1], parts[2], parts[3])
}
