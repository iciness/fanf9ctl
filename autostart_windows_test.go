//go:build windows

package main

import (
	"fmt"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// 在执行任何注册表操作前换成独立测试键。测试不接触真实的 Run 键。
func testRunEntry(t *testing.T) runEntry {
	t.Helper()
	e, err := currentRunEntry()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil || syscall.UTF16ToString(e.command) != `"`+exe+`" -tray` {
		t.Fatalf("unexpected startup command %q", syscall.UTF16ToString(e.command))
	}
	e.path, err = syscall.UTF16PtrFromString(fmt.Sprintf(`Software\fanf9ctl-test-%d-%d`, os.Getpid(), time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	if h, err := e.open(syscall.KEY_QUERY_VALUE, false); h != 0 || err != nil {
		t.Fatalf("temporary key not available: %v", err)
	}
	t.Cleanup(func() {
		r, _, _ := modAdvapi32.NewProc("RegDeleteKeyW").Call(syscall.HKEY_CURRENT_USER, uintptr(unsafe.Pointer(e.path)))
		if r != 0 && syscall.Errno(r) != syscall.ERROR_FILE_NOT_FOUND {
			t.Errorf("remove temporary key: %v", syscall.Errno(r))
		}
	})
	return e
}

func TestAutostartToggle(t *testing.T) {
	e := testRunEntry(t)
	if err := e.set(false); err != nil {
		t.Fatal(err)
	}
	if h, err := e.open(syscall.KEY_QUERY_VALUE, false); h != 0 || err != nil {
		t.Fatal("reading or disabling created a missing key", err)
	}
	for _, on := range []bool{true, true, false, false} {
		if err := e.set(on); err != nil {
			t.Fatal(err)
		}
		if active, err := e.read(); err != nil || active != on {
			t.Fatalf("set %v: got %v, %v", on, active, err)
		}
	}
}

func TestAutostartCommandLength(t *testing.T) {
	e := testRunEntry(t)
	e.command = make([]uint16, 262)
	if err := e.set(true); err == nil {
		t.Fatal("accepted an oversized Run entry")
	}
	if err := e.set(false); err != nil {
		t.Fatal(err)
	}
}

func TestAutostartPreservesConflicts(t *testing.T) {
	e := testRunEntry(t)
	h, err := e.open(syscall.KEY_SET_VALUE|syscall.KEY_QUERY_VALUE, true)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.RegCloseKey(h)
	other, _ := syscall.UTF16FromString(`"C:\另一份 程序\fanf9ctl.exe" -tray`)
	otherArgs := slices.Clone(e.command)
	otherArgs[len(otherArgs)-2] = 'X'
	for _, test := range []struct {
		typ uint32
		val []uint16
	}{
		{syscall.REG_SZ, other},
		{syscall.REG_SZ, append(slices.Clone(e.command), 'x', 0)},
		{syscall.REG_SZ, otherArgs},
		{syscall.REG_EXPAND_SZ, e.command},
		{syscall.REG_BINARY, e.command},
	} {
		r, _, _ := procRegSetValueExW.Call(uintptr(h), uintptr(unsafe.Pointer(e.name)), 0, uintptr(test.typ),
			uintptr(unsafe.Pointer(&test.val[0])), uintptr(2*len(test.val)))
		if r != 0 {
			t.Fatal(syscall.Errno(r))
		}
		if active, err := e.read(); active || err == nil {
			t.Fatalf("mistook another startup entry for ours (type %d, size %d, expected %d)", test.typ, len(test.val), len(e.command))
		}
		for _, on := range []bool{false, true} {
			if err := e.set(on); err == nil {
				t.Fatalf("ignored conflict setting %v", on)
			}
		}
		got := make([]uint16, len(test.val))
		size := uint32(2 * len(got))
		var typ uint32
		err := syscall.RegQueryValueEx(h, e.name, nil, &typ, (*byte)(unsafe.Pointer(&got[0])), &size)
		if err != nil || typ != test.typ || size != uint32(2*len(test.val)) || !slices.Equal(got, test.val) {
			t.Fatal("conflicting entry was changed", err)
		}
	}
}
