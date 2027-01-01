package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// FanCurve 的四个温区映射到实际档位。重复档位允许跳过不想使用的转速。
type FanCurve struct {
	Bands        [3]CurveBand `json:"bands"`
	Gears        [4]int       `json:"gears"`
	EmergencyCPU int          `json:"emergencyCPU"`
	EmergencyGPU int          `json:"emergencyGPU"`
	EmergencySec int          `json:"emergencySec"`
	Enabled      bool         `json:"enabled"`
}

// CurveBand 定义相邻温区间的升降阈值和连续满足条件的秒数。
type CurveBand struct {
	CPUUp   int `json:"cpuUp"`
	GPUUp   int `json:"gpuUp"`
	CPUDown int `json:"cpuDown"`
	GPUDown int `json:"gpuDown"`
	RiseSec int `json:"riseSec"`
	FallSec int `json:"fallSec"`
}

func DefaultFanCurve() FanCurve {
	return FanCurve{
		Bands: [3]CurveBand{
			{63, 54, 57, 48, 12, 90},
			{75, 66, 68, 60, 6, 60},
			{85, 76, 78, 70, 4, 45},
		},
		Gears:        [4]int{0, 1, 2, 3},
		EmergencyCPU: 90, EmergencyGPU: 82, EmergencySec: 2,
		Enabled: defaultTemperatureEnabled || alwaysUseTemperature,
	}
}

func (v FanCurve) Validate() error {
	for i, g := range v.Gears {
		if g < 0 || g > 3 || (i > 0 && g < v.Gears[i-1]) {
			return errors.New("各温区档位须在安静至超能之间，允许相同，不能逐级降低")
		}
	}
	for i, b := range v.Bands {
		if b.CPUDown < 20 || b.CPUUp > 94 || b.CPUDown >= b.CPUUp {
			return fmt.Errorf("第 %d 行 CPU 须在 20–94°C，降档温度须低于升档温度", i+1)
		}
		if b.GPUDown < 20 || b.GPUUp > 84 || b.GPUDown >= b.GPUUp {
			return fmt.Errorf("第 %d 行 GPU 须在 20–84°C，降档温度须低于升档温度", i+1)
		}
		if b.RiseSec < 0 || b.RiseSec > 120 || b.FallSec < 0 || b.FallSec > 600 {
			return fmt.Errorf("第 %d 行升档等待须为 0–120 秒，降档等待须为 0–600 秒", i+1)
		}
		if i > 0 {
			prev := v.Bands[i-1]
			if b.CPUUp <= prev.CPUUp || b.CPUDown <= prev.CPUDown || b.GPUUp <= prev.GPUUp || b.GPUDown <= prev.GPUDown {
				return fmt.Errorf("第 %d 行各温度须高于上一行对应温度", i+1)
			}
		}
	}
	if v.EmergencyCPU <= v.Bands[2].CPUUp || v.EmergencyCPU > 94 {
		return errors.New("CPU 紧急温度须高于最高升档温度且不超过 94°C")
	}
	if v.EmergencyGPU <= v.Bands[2].GPUUp || v.EmergencyGPU > 84 {
		return errors.New("GPU 紧急温度须高于最高升档温度且不超过 84°C")
	}
	if v.EmergencySec < 0 || v.EmergencySec > 10 {
		return errors.New("紧急等待须为 0–10 秒")
	}
	return nil
}

// 固定长度数组在 JSON 解码时会静默补零或截断。先核对长度和可合法为零的字段。
func readFanCurve(path string, enabled bool) (FanCurve, error) {
	var data struct {
		Bands                                    []json.RawMessage
		Gears                                    []*int
		EmergencyCPU, EmergencyGPU, EmergencySec int
		Enabled                                  bool
	}
	data.Enabled, data.EmergencySec = enabled, -1
	b, err := os.ReadFile(path)
	if err != nil {
		return FanCurve{}, err
	}
	if err := json.Unmarshal(b, &data); err != nil {
		return FanCurve{}, err
	}
	v := FanCurve{
		Enabled:      alwaysUseTemperature || data.Enabled,
		EmergencyCPU: data.EmergencyCPU, EmergencyGPU: data.EmergencyGPU, EmergencySec: data.EmergencySec,
	}
	if len(data.Bands) != len(v.Bands) || len(data.Gears) != len(v.Gears) {
		return FanCurve{}, errors.New("需要 3 组温度和 4 个档位")
	}
	for i, g := range data.Gears {
		if g == nil {
			return FanCurve{}, errors.New("缺少档位")
		}
		v.Gears[i] = *g
	}
	for i, raw := range data.Bands {
		v.Bands[i] = CurveBand{RiseSec: -1, FallSec: -1}
		if err := json.Unmarshal(raw, &v.Bands[i]); err != nil {
			return FanCurve{}, err
		}
	}
	return v, v.Validate()
}

// 在同一目录写入临时文件，完整落盘后再替换。失败时不覆盖原曲线。
func saveFanCurve(path string, v FanCurve) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".curve-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(b, '\n')); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// 仅在控制器初始化时调用。模拟器和真机互不读写对方的曲线。
func (c *Controller) initFanCurve(dir string, enabled bool) {
	name := "curve.json"
	if c.sim {
		name = "simulation-curve.json"
	}
	c.curvePath = filepath.Join(dir, name)
	v, err := readFanCurve(c.curvePath, enabled)
	if err != nil {
		v = DefaultFanCurve()
		v.Enabled = alwaysUseTemperature || enabled
		if !os.IsNotExist(err) {
			c.addLog("ERR", "", fmt.Sprintf("读取 %s 失败，已使用默认曲线 (%v)", name, err))
		}
	}
	c.curve = v
}

// dataDir 返回配置/状态文件所在目录；主题等界面偏好也保存在这里。
func (c *Controller) dataDir() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return filepath.Dir(c.curvePath)
}

func (c *Controller) GetFanCurve() FanCurve {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.curve
}

// 先保存，再一次性切换曲线并清空旧计时，不修改手动/自动模式或写入设备。
func (c *Controller) SetFanCurve(v FanCurve) error {
	if err := v.Validate(); err != nil {
		return err
	}
	v.Enabled = alwaysUseTemperature || v.Enabled
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := saveFanCurve(c.curvePath, v); err != nil {
		return fmt.Errorf("无法保存曲线 (%w)", err)
	}
	c.curve = v
	c.resetFanPolicyLocked()
	return nil
}
