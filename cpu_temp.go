package main

import (
	"math"
	"strings"
)

// cpuVendorFromIdentifier 从 PROCESSOR_IDENTIFIER 判断 CPU 厂商。
// 例："Intel64 Family 6 Model 154 Stepping 3, GenuineIntel"。
func cpuVendorFromIdentifier(ident string) string {
	s := strings.ToUpper(ident)
	switch {
	case strings.Contains(s, "GENUINEINTEL"):
		return "intel"
	case strings.Contains(s, "AUTHENTICAMD"):
		return "amd"
	default:
		return ""
	}
}

// intelTemperature 解码 Intel IA32_PACKAGE_THERM_STATUS / IA32_THERM_STATUS。
// 温度 = TjMax - bits[22:16]；bit31 表示读数有效。
func intelTemperature(tjMax int, status uint64) int {
	if tjMax < 50 || tjMax > 125 || status&0x80000000 == 0 {
		return 0
	}
	t := tjMax - int((status>>16)&0x7f)
	if t < 1 || t > 120 {
		return 0
	}
	return t
}

// amdTemperature 解码 Family 17h+ 的 THM_TCON_CUR_TMP（SMN 0x59800）。
// bits[31:21] 每格 0.125°C；部分型号需再减 49°C。
func amdTemperature(raw uint32) int {
	if raw == 0 {
		return 0
	}
	offset := 0.0
	if raw&0x80000 != 0 || raw&0x30000 == 0x30000 {
		offset = -49
	}
	t := int(math.Round(float64((raw>>21)*125)/1000.0 + offset))
	if t < 1 || t > 120 {
		return 0
	}
	return t
}
