package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// cpuTempSample 是旧版后台温度服务发布给普通权限界面的样本；
// 新版服务优先通过 temp_shared_windows.go 的命名共享内存发布，这里保留兼容读写。
type cpuTempSample struct {
	CPU     int    `json:"cpu"`
	Updated int64  `json:"updated"`
	Source  string `json:"source,omitempty"`
	Version string `json:"version,omitempty"`
}

func cpuTempSamplePath() string {
	base := os.Getenv("ProgramData")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "fanf9ctl", "cpu-temp.json")
}

func readCPUTempSample(path string, now time.Time) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var s cpuTempSample
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0
	}
	return validCPUTempSample(s.CPU, s.Updated, now)
}

// validCPUTempSample 校验温度和样本年龄；文件回退与共享内存通道共用同一规则。
func validCPUTempSample(cpu int, updated int64, now time.Time) int {
	age := now.Unix() - updated
	if age < -5 || age > 8 || cpu < 1 || cpu > 120 {
		return 0
	}
	return cpu
}

func writeCPUTempSample(path string, s cpuTempSample) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
