//go:build windows

package main

import (
	"fmt"
	"os"
	"testing"
	"time"
	"unsafe"
)

func TestSharedTempSample(t *testing.T) {
	name := fmt.Sprintf(`Local\FanF9Ctl.Test.%d.%d`, os.Getpid(), time.Now().UnixNano())
	now := time.Unix(1700000000, 0)
	if got := readCPUTempSampleShared(name, now); got != 0 {
		t.Fatalf("missing mapping returned %d", got)
	}
	w, err := openTempSharedWriter(name)
	if err != nil {
		t.Fatalf("create shared sample: %v", err)
	}
	closed := false
	defer func() {
		if !closed {
			w.close()
		}
	}()
	if !tempSampleMappingExists(name) {
		t.Fatal("mapping was not visible after creation")
	}
	if got := readCPUTempSampleShared(name, now); got != 0 {
		t.Fatalf("empty mapping returned temperature %d", got)
	}
	w.publish(57, now)
	if got := readCPUTempSampleShared(name, now); got != 57 {
		t.Fatalf("shared sample = %d, want 57", got)
	}
	if got := readCPUTempSampleShared(name, now.Add(9*time.Second)); got != 0 {
		t.Fatalf("stale shared sample accepted: %d", got)
	}
	if got := readCPUTempSampleShared(name, now.Add(-6*time.Second)); got != 0 {
		t.Fatalf("future shared sample accepted: %d", got)
	}
	// 保留序号不变，只破坏魔数，读取方仍须拒绝。
	badMagic := [4]byte{}
	procTempRtlMoveMemory.Call(w.view, uintptr(unsafe.Pointer(&badMagic[0])), 4)
	if got := readCPUTempSampleShared(name, now); got != 0 {
		t.Fatalf("shared sample with wrong magic accepted: %d", got)
	}
	w.close()
	closed = true
	if got := readCPUTempSampleShared(name, now); got != 0 {
		t.Fatalf("closed mapping still returned %d", got)
	}
	if tempSampleMappingExists(name) {
		t.Fatal("mapping still exists after all handles are closed")
	}
}
