package main

import "testing"

func TestCPUVendorFromIdentifier(t *testing.T) {
	cases := map[string]string{
		"Intel64 Family 6 Model 154 Stepping 3, GenuineIntel": "intel",
		"AMD64 Family 25 Model 80 Stepping 0, AuthenticAMD":   "amd",
		"unknown": "",
	}
	for in, want := range cases {
		if got := cpuVendorFromIdentifier(in); got != want {
			t.Fatalf("vendor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIntelTemperature(t *testing.T) {
	if got := intelTemperature(100, (1<<31)|(30<<16)); got != 70 {
		t.Fatalf("valid reading = %d, want 70", got)
	}
	if got := intelTemperature(100, 30<<16); got != 0 {
		t.Fatalf("invalid status accepted: %d", got)
	}
	if got := intelTemperature(100, (1<<31)|(100<<16)); got != 0 {
		t.Fatalf("out-of-range temperature accepted: %d", got)
	}
	if got := intelTemperature(40, (1<<31)|(5<<16)); got != 0 {
		t.Fatalf("invalid TjMax accepted: %d", got)
	}
}

func TestAMDTemperature(t *testing.T) {
	if got := amdTemperature(400 << 21); got != 50 {
		t.Fatalf("plain Tctl = %d, want 50", got)
	}
	if got := amdTemperature((792 << 21) | 0x30000); got != 50 {
		t.Fatalf("Tctl with -49 offset = %d, want 50", got)
	}
	if got := amdTemperature(0); got != 0 {
		t.Fatalf("zero raw accepted: %d", got)
	}
	if got := amdTemperature((1600 << 21) & 0xffffffff); got > 120 {
		t.Fatalf("out-of-range reading accepted: %d", got)
	}
}
