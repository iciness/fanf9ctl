//go:build windows

package main

import (
	"sync"
	"syscall"
	"time"
	"unsafe"
)

type nvmlProcs struct {
	init, count, handle, temp *syscall.LazyProc
}

var (
	nvmlMu      sync.Mutex
	nvmlReady   bool
	nvmlRetryAt time.Time
	nvml        nvmlProcs
)

// readNVMLGPUTemp 通过 NVIDIA 驱动自带的 NVML 读取温度，不依赖 Afterburner。
func readNVMLGPUTemp() int {
	nvmlMu.Lock()
	defer nvmlMu.Unlock()
	if !nvmlReady {
		if time.Now().Before(nvmlRetryAt) {
			return 0
		}
		dll := syscall.NewLazyDLL("nvml.dll")
		if err := dll.Load(); err != nil {
			nvmlRetryAt = time.Now().Add(30 * time.Second)
			return 0
		}
		api := nvmlProcs{
			init:   dll.NewProc("nvmlInit_v2"),
			count:  dll.NewProc("nvmlDeviceGetCount_v2"),
			handle: dll.NewProc("nvmlDeviceGetHandleByIndex_v2"),
			temp:   dll.NewProc("nvmlDeviceGetTemperature"),
		}
		if r, _, _ := api.init.Call(); r != 0 {
			nvmlRetryAt = time.Now().Add(30 * time.Second)
			return 0
		}
		nvml = api
		nvmlReady = true
	}
	var count uint32
	if r, _, _ := nvml.count.Call(uintptr(unsafe.Pointer(&count))); r != 0 || count == 0 {
		return 0
	}
	if count > 32 {
		count = 32
	}
	maxTemp := 0
	for i := uint32(0); i < count; i++ {
		var h uintptr
		if r, _, _ := nvml.handle.Call(uintptr(i), uintptr(unsafe.Pointer(&h))); r != 0 || h == 0 {
			continue
		}
		var t uint32
		if r, _, _ := nvml.temp.Call(h, 0, uintptr(unsafe.Pointer(&t))); r == 0 && t > 0 && t < 200 && int(t) > maxTemp {
			maxTemp = int(t)
		}
	}
	return maxTemp
}
