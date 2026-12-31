package main

import (
	"errors"
	"fmt"
	"time"
)

var errLinkClosed = errors.New("设备已断开")

// 05/0f 与 06/0f 没有事务编号。只允许一个配置请求在途，由 readLoop
// 转交对应回复，转速、握手和无关的旧通知不能改变风扇模式。
type configWaiter struct {
	request Frame
	reply   chan Frame
}

func (w *configWaiter) accept(b []byte) bool {
	if len(b) < frameLen {
		return false
	}
	f := Frame(b)
	switch w.request[1] {
	case cmdRead:
		if [5]byte(b) != [5]byte(w.request[:]) || f == w.request {
			return false
		}
	case cmdSet:
		if !ParseEcho(w.request[:], b) {
			return false
		}
	default:
		return false
	}
	select {
	case w.reply <- f:
	default:
	}
	return true
}

// 调用者持有 setMu。等待蓝牙回复时释放 mu，允许断开连接和刷新界面。
func (c *Controller) configRequest(lk link, f Frame, note string) (Frame, error) {
	c.mu.Lock()
	if lk == nil || c.lk != lk {
		c.mu.Unlock()
		return Frame{}, errLinkClosed
	}
	done := c.stopCh
	w := &configWaiter{request: f, reply: make(chan Frame, 1)}
	c.waiter = w
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.waiter == w {
			c.waiter = nil
		}
		c.mu.Unlock()
	}()
	if err := c.send(lk, f, note); err != nil {
		return Frame{}, err
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
		return Frame{}, errLinkClosed
	case reply := <-w.reply:
		return reply, nil
	case <-timer.C:
		err := fmt.Errorf("%s未收到匹配的回复", note)
		if f[1] == cmdSet {
			// 写入可能已经生效，重连核对，不能直接重发旧档位。
			c.mu.Lock()
			if c.lk == lk {
				c.pendingSet = f
			}
			c.mu.Unlock()
			c.dropLink(lk, err.Error())
		}
		return Frame{}, err
	}
}

func (c *Controller) writeConfig(lk link, f Frame, note string) error {
	if _, err := c.configRequest(lk, f, note); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lk != lk {
		return errLinkClosed
	}
	if c.baseFrame[5+offSpeed] != f[5+offSpeed] {
		c.lastWrite = time.Now()
	}
	c.lastSet, c.baseFrame = f, f
	c.pendingSet = Frame{}
	c.lastErr = ""
	return nil
}

func (c *Controller) reapply(lk link) {
	c.setMu.Lock()
	defer c.setMu.Unlock()
	c.mu.Lock()
	f := c.lastSet
	c.mu.Unlock()
	if f[0] == 0 || !c.syncDeviceLocked(lk) {
		return
	}
	c.mu.Lock()
	same := c.lk == lk && c.lastSet == f && c.baseFrame == f
	c.mu.Unlock()
	if same {
		_ = c.writeConfig(lk, f, "周期重发设置 06/0f")
	}
}
