package main

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestMAHMReadings(t *testing.T) {
	const now = 1700000000
	b := make([]byte, mahmHeaderSize+mahmEntrySize*5)
	put := binary.LittleEndian.PutUint32
	for i, n := range []uint32{0x4d41484d, 0x20000, 32, 5, 1324, now} {
		put(b[4*i:], n)
	}
	set := func(i int, id uint32, value float32, units string) {
		e := b[mahmHeaderSize+i*mahmEntrySize:]
		copy(e[260:], units+"\x00")
		put(e[1300:], math.Float32bits(value))
		put(e[1320:], id)
	}
	set(0, mahmCPU, 60.8, "\xb0C")
	set(1, mahmGPU, 46, "°C")
	set(2, mahmGPU, 57, "C")
	set(3, 0x90, 98, "%")
	set(4, mahmCPU, 108, "°F")
	if c, g := parseMAHM(b, now); c != 61 || g != 57 {
		t.Fatalf("CPU/GPU = %d/%d", c, g)
	}
	for _, value := range []float32{math.MaxFloat32, float32(math.NaN()), 0, -1, 255} {
		set(0, mahmCPU, value, "C")
		if c, g := parseMAHM(b, now); c != 0 || g != 57 {
			t.Fatalf("Bad CPU value %v, got %d/%d", value, c, g)
		}
	}
	for _, stamp := range []int64{now - 8, now + 8} {
		if _, g := parseMAHM(b, stamp); g != 0 {
			t.Fatal("invalid timestamp accepted")
		}
	}
	for _, size := range []int{0, 31, len(b) - 1} {
		if _, g := parseMAHM(b[:size], now); g != 0 {
			t.Fatal("truncated map accepted")
		}
	}
	for _, at := range []int{0, 4, 8, 12, 16} {
		invalid := append([]byte(nil), b...)
		put(invalid[at:], 0xffffffff)
		if mahmSize(invalid, now) != 0 {
			t.Fatalf("invalid header at %d accepted", at)
		}
	}
}
