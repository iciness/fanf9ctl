package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCPUTempSampleRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cpu-temp.json")
	now := time.Unix(1700000000, 0)
	if err := writeCPUTempSample(path, cpuTempSample{CPU: 57, Updated: now.Unix(), Source: "PawnIO"}); err != nil {
		t.Fatal(err)
	}
	if got := readCPUTempSample(path, now); got != 57 {
		t.Fatalf("round trip = %d, want 57", got)
	}
	if got := readCPUTempSample(path, now.Add(9*time.Second)); got != 0 {
		t.Fatalf("stale sample accepted: %d", got)
	}
	if err := writeCPUTempSample(path, cpuTempSample{CPU: 0, Updated: now.Unix()}); err != nil {
		t.Fatal(err)
	}
	if got := readCPUTempSample(path, now); got != 0 {
		t.Fatalf("zero temperature accepted: %d", got)
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readCPUTempSample(path, now); got != 0 {
		t.Fatalf("invalid JSON accepted: %d", got)
	}
}
