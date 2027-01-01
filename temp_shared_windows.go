//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

// 温度服务运行在会话 0，界面通常运行在用户会话，因此样本放在 Global 命名空间。
// 共享内存只授予普通用户读权限；互斥体只授予等待和释放所需的同步权限。
// 两个对象都随服务退出自动销毁。
const (
	tempSampleMappingName   = `Global\FanF9Ctl.TempSample.v1`
	tempSampleLockSuffix    = ".Lock"
	tempSampleMappingSize   = 24
	tempSamplePayloadSize   = 24
	tempSampleMagic         = 0x31543946 // "F9T1"
	tempSampleProtocol      = 1
	tempSampleMappingSDDL   = "D:(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x0004;;;AU)"
	tempSampleMutexSDDL     = "D:(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x00100001;;;AU)"
	tempSampleMutexAccess   = 0x00100001 // SYNCHRONIZE | MUTEX_MODIFY_STATE
	tempSampleLockTimeoutMS = 100
)

var (
	tempSharedKernel              = syscall.NewLazyDLL("kernel32.dll")
	procOpenTempMapping           = tempSharedKernel.NewProc("OpenFileMappingW")
	procCreateTempMutex           = tempSharedKernel.NewProc("CreateMutexW")
	procOpenTempMutex             = tempSharedKernel.NewProc("OpenMutexW")
	procWaitTempMutex             = tempSharedKernel.NewProc("WaitForSingleObject")
	procReleaseTempMutex          = tempSharedKernel.NewProc("ReleaseMutex")
	procTempRtlMoveMemory         = tempSharedKernel.NewProc("RtlMoveMemory")
	procTempLocalFree             = tempSharedKernel.NewProc("LocalFree")
	tempSharedAdvapi              = syscall.NewLazyDLL("advapi32.dll")
	procConvertSecurityDescriptor = tempSharedAdvapi.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
)

// tempSharedWriter 持有服务进程的映射视图和跨进程互斥体。
type tempSharedWriter struct {
	mapping syscall.Handle
	view    uintptr
	mutex   syscall.Handle
}

// tempSecurityDescriptor 把 SDDL 转成可传给 Win32 的 SECURITY_ATTRIBUTES；调用方负责 LocalFree。
func tempSecurityDescriptor(sddl string) (unsafe.Pointer, error) {
	ptr, err := syscall.UTF16PtrFromString(sddl)
	if err != nil {
		return nil, err
	}
	var sd unsafe.Pointer
	ok, _, callErr := procConvertSecurityDescriptor.Call(
		uintptr(unsafe.Pointer(ptr)), 1, uintptr(unsafe.Pointer(&sd)), 0)
	runtime.KeepAlive(ptr)
	if ok == 0 {
		return nil, fmt.Errorf("创建对象安全描述符失败: %w", callErr)
	}
	return sd, nil
}

func tempSecurityAttributes(sd unsafe.Pointer) syscall.SecurityAttributes {
	return syscall.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(syscall.SecurityAttributes{})),
		SecurityDescriptor: uintptr(sd),
	}
}

func openTempSharedWriter(name string) (*tempSharedWriter, error) {
	if name == "" {
		return nil, fmt.Errorf("共享内存名称为空")
	}
	mapSD, err := tempSecurityDescriptor(tempSampleMappingSDDL)
	if err != nil {
		return nil, err
	}
	defer procTempLocalFree.Call(uintptr(mapSD))
	mapSA := tempSecurityAttributes(mapSD)
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	mapping, err := syscall.CreateFileMapping(syscall.InvalidHandle, &mapSA, syscall.PAGE_READWRITE, 0, tempSampleMappingSize, namePtr)
	runtime.KeepAlive(namePtr)
	runtime.KeepAlive(mapSA)
	runtime.KeepAlive(mapSD)
	if err != nil {
		return nil, fmt.Errorf("创建共享内存失败: %w", err)
	}
	view, err := syscall.MapViewOfFile(mapping, syscall.FILE_MAP_WRITE, 0, 0, tempSampleMappingSize)
	if err != nil {
		_ = syscall.CloseHandle(mapping)
		return nil, fmt.Errorf("映射共享内存失败: %w", err)
	}
	mutexSD, err := tempSecurityDescriptor(tempSampleMutexSDDL)
	if err != nil {
		_ = syscall.UnmapViewOfFile(view)
		_ = syscall.CloseHandle(mapping)
		return nil, err
	}
	defer procTempLocalFree.Call(uintptr(mutexSD))
	mutexSA := tempSecurityAttributes(mutexSD)
	lockName, err := syscall.UTF16PtrFromString(name + tempSampleLockSuffix)
	if err != nil {
		_ = syscall.UnmapViewOfFile(view)
		_ = syscall.CloseHandle(mapping)
		return nil, err
	}
	mutex, _, mutexErr := procCreateTempMutex.Call(uintptr(unsafe.Pointer(&mutexSA)), 0, uintptr(unsafe.Pointer(lockName)))
	runtime.KeepAlive(lockName)
	runtime.KeepAlive(mutexSA)
	runtime.KeepAlive(mutexSD)
	if mutex == 0 {
		_ = syscall.UnmapViewOfFile(view)
		_ = syscall.CloseHandle(mapping)
		return nil, fmt.Errorf("创建共享内存互斥体失败: %w", mutexErr)
	}
	return &tempSharedWriter{mapping: mapping, view: view, mutex: syscall.Handle(mutex)}, nil
}

func (w *tempSharedWriter) publish(cpu int, now time.Time) {
	if w == nil || w.view == 0 || w.mutex == 0 || cpu < 1 || cpu > 120 {
		return
	}
	r, _, _ := procWaitTempMutex.Call(uintptr(w.mutex), tempSampleLockTimeoutMS)
	if r != 0 && r != 0x80 { // WAIT_OBJECT_0 或 WAIT_ABANDONED
		return
	}
	// 加锁期间完成 24 字节快照复制；读取方也只在这里读取，不会读到半份样本。
	var payload [tempSamplePayloadSize]byte
	binary.LittleEndian.PutUint32(payload[0:4], tempSampleMagic)
	binary.LittleEndian.PutUint32(payload[4:8], uint32(cpu))
	binary.LittleEndian.PutUint64(payload[8:16], uint64(now.Unix()))
	binary.LittleEndian.PutUint32(payload[16:20], tempSampleProtocol)
	procTempRtlMoveMemory.Call(w.view, uintptr(unsafe.Pointer(&payload[0])), tempSamplePayloadSize)
	runtime.KeepAlive(payload)
	_, _, _ = procReleaseTempMutex.Call(uintptr(w.mutex))
}

func (w *tempSharedWriter) close() {
	if w == nil {
		return
	}
	if w.view != 0 {
		_ = syscall.UnmapViewOfFile(w.view)
		w.view = 0
	}
	if w.mapping != 0 {
		_ = syscall.CloseHandle(w.mapping)
		w.mapping = 0
	}
	if w.mutex != 0 {
		_ = syscall.CloseHandle(w.mutex)
		w.mutex = 0
	}
}

// readCPUTempSampleShared 从命名共享内存读取一份稳定且未过期的 CPU 温度。
func readCPUTempSampleShared(name string, now time.Time) int {
	if name == "" {
		return 0
	}
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	h, _, _ := procOpenTempMapping.Call(syscall.FILE_MAP_READ, 0, uintptr(unsafe.Pointer(namePtr)))
	runtime.KeepAlive(namePtr)
	if h == 0 {
		return 0
	}
	handle := syscall.Handle(h)
	view, err := syscall.MapViewOfFile(handle, syscall.FILE_MAP_READ, 0, 0, tempSampleMappingSize)
	_ = syscall.CloseHandle(handle)
	if err != nil {
		return 0
	}
	defer syscall.UnmapViewOfFile(view)
	lockName, err := syscall.UTF16PtrFromString(name + tempSampleLockSuffix)
	if err != nil {
		return 0
	}
	lock, _, _ := procOpenTempMutex.Call(tempSampleMutexAccess, 0, uintptr(unsafe.Pointer(lockName)))
	runtime.KeepAlive(lockName)
	if lock == 0 {
		return 0
	}
	mutex := syscall.Handle(lock)
	defer syscall.CloseHandle(mutex)
	r, _, _ := procWaitTempMutex.Call(uintptr(mutex), tempSampleLockTimeoutMS)
	if r != 0 && r != 0x80 {
		return 0
	}
	var payload [tempSamplePayloadSize]byte
	procTempRtlMoveMemory.Call(uintptr(unsafe.Pointer(&payload[0])), view, tempSamplePayloadSize)
	runtime.KeepAlive(payload)
	_, _, _ = procReleaseTempMutex.Call(uintptr(mutex))
	if binary.LittleEndian.Uint32(payload[0:4]) != tempSampleMagic ||
		binary.LittleEndian.Uint32(payload[16:20]) != tempSampleProtocol {
		return 0
	}
	cpu := int(int32(binary.LittleEndian.Uint32(payload[4:8])))
	updated := int64(binary.LittleEndian.Uint64(payload[8:16]))
	return validCPUTempSample(cpu, updated, now)
}

// tempSampleMappingExists 检查当前是否有可用服务发布的共享内存（不要求样本仍然新鲜）。
func tempSampleMappingExists(name string) bool {
	if name == "" {
		return false
	}
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	h, _, _ := procOpenTempMapping.Call(syscall.FILE_MAP_READ, 0, uintptr(unsafe.Pointer(namePtr)))
	runtime.KeepAlive(namePtr)
	if h == 0 {
		return false
	}
	_ = syscall.CloseHandle(syscall.Handle(h))
	return true
}

// tempSampleChannelInfo 返回当前实际使用的传递通道和 CPU 温度，供设置页显示。
func tempSampleChannelInfo(now time.Time) (string, int) {
	if cpu := readCPUTempSampleShared(tempSampleMappingName, now); cpu > 0 {
		return "共享内存 · " + tempSampleMappingName, cpu
	}
	if cpu := readCPUTempSample(cpuTempSamplePath(), now); cpu > 0 {
		return "旧版 JSON 文件回退（请安装 / 更新服务）", cpu
	}
	if tempSampleMappingExists(tempSampleMappingName) {
		return "共享内存 · 等待有效样本", 0
	}
	return "未检测到温度样本", 0
}
