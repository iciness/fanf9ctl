//go:build windows

package main

import "time"

func readCPUServiceTemp() int {
	now := time.Now()
	if cpu := readCPUTempSampleShared(tempSampleMappingName, now); cpu > 0 {
		return cpu
	}
	// 旧版服务仍写入 JSON 文件；保留只读回退，服务更新后自动改用共享内存。
	return readCPUTempSample(cpuTempSamplePath(), now)
}

// readHostTemperatures 汇总当前可用的温度源：PawnIO（直接或后台服务）、Afterburner 共享内存、NVML。
// 返回值第二项表示 CPU 温度当前是否可以通过安装后台服务来启用。
func readHostTemperatures() (thermalReading, bool) {
	cpu, gpu := afterburnerTemperatures()
	if p := directPawnIOCPU(); p > 0 {
		cpu = p
	} else if s := readCPUServiceTemp(); s > 0 {
		cpu = s
	}
	if n := readNVMLGPUTemp(); n > 0 {
		gpu = n
	}
	return thermalReading{CPU: cpu, GPU: gpu}, cpu == 0 && pawnIOCanUseService()
}
