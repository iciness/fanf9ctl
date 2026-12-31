package main

import (
	"bytes"
	"encoding/binary"
	"math"
)

// 对应 MSI Afterburner SDK Include/MAHMSharedMemory.h v2。
// 头部 time 字段在 64 位 Windows 上也使用 32 位 time_t。
const (
	mahmHeaderSize = 32
	mahmEntrySize  = 1324
	mahmGPU        = 0x00
	mahmCPU        = 0x80
)

func mahmSize(b []byte, now int64) int {
	if len(b) < mahmHeaderSize {
		return 0
	}
	u32 := binary.LittleEndian.Uint32
	if u32(b) != 0x4d41484d || u32(b[4:]) != 0x20000 ||
		u32(b[8:]) != mahmHeaderSize || u32(b[16:]) != mahmEntrySize {
		return 0
	}
	n := u32(b[12:])
	age := now - int64(u32(b[20:]))
	if n == 0 || n > 2048 || age < -1 || age > 6 {
		return 0
	}
	return mahmHeaderSize + int(n)*mahmEntrySize
}

func parseMAHM(b []byte, now int64) (cpu, gpu int) {
	size := mahmSize(b, now)
	if size == 0 || size > len(b) {
		return 0, 0
	}
	for offset := mahmHeaderSize; offset < size; offset += mahmEntrySize {
		e := b[offset : offset+mahmEntrySize]
		id := binary.LittleEndian.Uint32(e[1320:])
		if id != mahmCPU && id != mahmGPU {
			continue
		}
		units, _, _ := bytes.Cut(e[260:520], []byte{0})
		switch string(units) {
		case "C", "\xb0C", "°C", "℃":
		default:
			continue
		}
		value := math.Float32frombits(binary.LittleEndian.Uint32(e[1300:]))
		if !(value >= 1 && value <= 120) { // 也会排除 NaN 和无效哨兵 FLT_MAX
			continue
		}
		v := int(value + 0.5)
		if id == mahmCPU {
			cpu = max(cpu, v)
		} else {
			gpu = max(gpu, v)
		}
	}
	return
}
