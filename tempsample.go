package main

import "time"

const (
	tempSampleInterval = 2 * time.Second
	tempMaxAge         = 6 * time.Second
)

// tempLoop 独立于蓝牙连接和自动模式，持续为界面采样 CPU/GPU 温度。
func (c *Controller) tempLoop() {
	c.sampleTemperatures()
	t := time.NewTicker(tempSampleInterval)
	defer t.Stop()
	for range t.C {
		c.sampleTemperatures()
	}
}

func (c *Controller) sampleTemperatures() thermalReading {
	r, canEnable := readHostTemperatures()
	c.mu.Lock()
	c.temps = r
	c.tempsAt = time.Now()
	c.tempCanEnable = canEnable
	c.mu.Unlock()
	return r
}

func (c *Controller) latestTemperatures(maxAge time.Duration) thermalReading {
	c.mu.Lock()
	fresh := time.Since(c.tempsAt) <= maxAge
	r := c.temps
	c.mu.Unlock()
	if fresh {
		return r
	}
	return c.sampleTemperatures()
}

// autoEnableCPUTemp 在直接打开窗口时主动请求一次管理员权限来安装温度服务。
// -tray（开机自启）不会调用它，避免登录时弹 UAC。
func (c *Controller) autoEnableCPUTemp() {
	time.Sleep(1200 * time.Millisecond)
	// 已经存在共享内存通道就不需要 UAC；旧版服务只有 JSON 文件，会在这里提示更新一次。
	if tempSampleMappingExists(tempSampleMappingName) || !pawnIOCanUseService() {
		return
	}
	_ = launchTempServiceInstall()
}
