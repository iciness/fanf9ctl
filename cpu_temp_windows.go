//go:build windows

package main

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

// 官方 PawnIO.Modules 0.2.12 签名模块（LGPL-2.1-or-later，见 pawnio/COPYING）。
//
//go:embed pawnio/IntelMSR.bin
var pawnIntelMSR []byte

//go:embed pawnio/AMDFamily17.bin
var pawnAMDFamily17 []byte

var errPawnDenied = errors.New("PawnIO 需要管理员权限")

type pawnProcs struct {
	open, load, execute, close *syscall.LazyProc
}

var (
	pawnLibOnce sync.Once
	pawnLib     *pawnProcs
	pawnLibErr  error
)

func findPawnIOLib() string {
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		base := os.Getenv(env)
		if base == "" {
			continue
		}
		p := filepath.Join(base, "PawnIO", "PawnIOLib.dll")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func getPawnLib() (*pawnProcs, error) {
	pawnLibOnce.Do(func() {
		p := findPawnIOLib()
		if p == "" {
			pawnLibErr = errors.New("未安装 PawnIO（找不到 PawnIOLib.dll）")
			return
		}
		dll := syscall.NewLazyDLL(p)
		if err := dll.Load(); err != nil {
			pawnLibErr = fmt.Errorf("加载 PawnIOLib.dll 失败: %w", err)
			return
		}
		pawnLib = &pawnProcs{
			open:    dll.NewProc("pawnio_open"),
			load:    dll.NewProc("pawnio_load"),
			execute: dll.NewProc("pawnio_execute"),
			close:   dll.NewProc("pawnio_close"),
		}
	})
	return pawnLib, pawnLibErr
}

type pawnCPUReader struct {
	lib    *pawnProcs
	handle uintptr
	vendor string
	tjMax  int
	mu     sync.Mutex
}

func currentCPUVendor() string {
	return cpuVendorFromIdentifier(os.Getenv("PROCESSOR_IDENTIFIER"))
}

func newPawnCPUReader() (*pawnCPUReader, error) {
	vendor := currentCPUVendor()
	if vendor != "intel" && vendor != "amd" {
		return nil, errors.New("当前 CPU 厂商不受 PawnIO 温度模块支持")
	}
	lib, err := getPawnLib()
	if err != nil {
		return nil, err
	}
	blob, module := pawnAMDFamily17, "AMDFamily17.bin"
	if vendor == "intel" {
		blob, module = pawnIntelMSR, "IntelMSR.bin"
	}
	var h uintptr
	r, _, _ := lib.open.Call(uintptr(unsafe.Pointer(&h)))
	if hr := int32(r); hr < 0 {
		if uint32(hr) == 0x80070005 {
			return nil, errPawnDenied
		}
		return nil, fmt.Errorf("打开 PawnIO 失败（HRESULT 0x%08x）", uint32(hr))
	}
	if h == 0 {
		return nil, errors.New("PawnIO 未返回句柄")
	}
	r, _, _ = lib.load.Call(h, uintptr(unsafe.Pointer(&blob[0])), uintptr(len(blob)))
	if hr := int32(r); hr < 0 {
		lib.close.Call(h)
		return nil, fmt.Errorf("加载 PawnIO 模块 %s 失败（HRESULT 0x%08x）", module, uint32(hr))
	}
	reader := &pawnCPUReader{lib: lib, handle: h, vendor: vendor}
	if vendor == "intel" {
		v, err := reader.readMSR(0x1a2)
		if err != nil {
			reader.Close()
			return nil, err
		}
		reader.tjMax = int((v >> 16) & 0xff)
		if reader.tjMax < 50 || reader.tjMax > 125 {
			reader.Close()
			return nil, fmt.Errorf("读取 Intel TjMax 失败（%d°C）", reader.tjMax)
		}
	}
	return reader, nil
}

func (r *pawnCPUReader) Close() {
	if r.handle != 0 {
		r.lib.close.Call(r.handle)
		r.handle = 0
	}
}

func (r *pawnCPUReader) call(name string, in uint64) (uint64, error) {
	fn, err := syscall.BytePtrFromString(name)
	if err != nil {
		return 0, err
	}
	inBuf := [1]uint64{in}
	outBuf := [1]uint64{}
	var written uintptr
	hr, _, _ := r.lib.execute.Call(r.handle, uintptr(unsafe.Pointer(fn)),
		uintptr(unsafe.Pointer(&inBuf[0])), 1,
		uintptr(unsafe.Pointer(&outBuf[0])), 1,
		uintptr(unsafe.Pointer(&written)))
	if int32(hr) < 0 {
		return 0, fmt.Errorf("PawnIO %s 失败（HRESULT 0x%08x）", name, uint32(int32(hr)))
	}
	if written < 1 {
		return 0, fmt.Errorf("PawnIO %s 未返回数据", name)
	}
	return outBuf[0], nil
}

func (r *pawnCPUReader) readMSR(msr uint32) (uint64, error) {
	return r.call("ioctl_read_msr", uint64(msr))
}

func (r *pawnCPUReader) readSMN(addr uint32) (uint64, error) {
	return r.call("ioctl_read_smn", uint64(addr))
}

var (
	tempKernel          = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutexW    = tempKernel.NewProc("CreateMutexW")
	procWaitForSingle   = tempKernel.NewProc("WaitForSingleObject")
	procReleaseMutex    = tempKernel.NewProc("ReleaseMutex")
	procCloseTempHandle = tempKernel.NewProc("CloseHandle")
)

// PawnIO.Modules 要求访问 AMD SMN 前取得 Access_PCI 互斥体；取不到时仍可只读尝试。
func lockAccessPCI() func() {
	name, _ := syscall.UTF16PtrFromString(`Global\Access_PCI`)
	h, _, _ := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return func() {}
	}
	w, _, _ := procWaitForSingle.Call(h, 1000)
	if w != 0 && w != 0x80 {
		procCloseTempHandle.Call(h)
		return func() {}
	}
	return func() {
		procReleaseMutex.Call(h)
		procCloseTempHandle.Call(h)
	}
}

func (r *pawnCPUReader) Read() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.handle == 0 {
		return 0
	}
	switch r.vendor {
	case "intel":
		for _, msr := range []uint32{0x1b1, 0x19c} {
			v, err := r.readMSR(msr)
			if err == nil {
				if t := intelTemperature(r.tjMax, v); t > 0 {
					return t
				}
			}
		}
	case "amd":
		unlock := lockAccessPCI()
		v, err := r.readSMN(0x00059800)
		unlock()
		if err == nil {
			return amdTemperature(uint32(v))
		}
	}
	return 0
}

var (
	pawnDirectOnce sync.Once
	pawnDirect     *pawnCPUReader
	pawnDirectErr  error
)

// directPawnIOCPU 在进程内直接读取；普通权限下 PawnIO 会返回拒绝访问。
func directPawnIOCPU() int {
	pawnDirectOnce.Do(func() {
		pawnDirect, pawnDirectErr = newPawnCPUReader()
	})
	if pawnDirect == nil {
		return 0
	}
	return pawnDirect.Read()
}

// pawnIOCanUseService 表示“当前不是管理员，但 PawnIO 可用，安装后台温度服务即可读取”。
func pawnIOCanUseService() bool {
	pawnDirectOnce.Do(func() {
		pawnDirect, pawnDirectErr = newPawnCPUReader()
	})
	return pawnDirect == nil && errors.Is(pawnDirectErr, errPawnDenied) && findPawnIOLib() != ""
}
