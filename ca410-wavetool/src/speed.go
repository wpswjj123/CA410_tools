package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lxn/walk"
)

// ============================================================ 通信速率切换
// CA-410 支持 BPS 命令在线切换波特率：
//   - 响应会以「旧」波特率返回，收到后再切主机
//   - 切换后需等 50ms 才能继续通信
//   - 探头设置断电即恢复 38400（数据处理器会保存）
// 因此断电即可安全回退，不会把设备锁死。

var speedChoices = []int{38400, 57600, 115200, 230400}

// cfgPath 配置文件放在 exe 同目录
func cfgPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "ca410tool.cfg"
	}
	return filepath.Join(filepath.Dir(exe), "ca410tool.cfg")
}

func loadCfgBaud() int {
	data, err := os.ReadFile(cfgPath())
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "baud=") {
			if v, e := strconv.Atoi(strings.TrimPrefix(line, "baud=")); e == nil {
				return v
			}
		}
	}
	return 0
}

func saveCfgBaud(baud int) {
	_ = os.WriteFile(cfgPath(), []byte(fmt.Sprintf("baud=%d\n", baud)), 0644)
}

// onSwitchSpeed 在线切换波特率
func (a *App) onSwitchSpeed() {
	if a.ser == nil {
		walk.MsgBox(a.mw, "提示", "请先打开串口", walk.MsgBoxIconWarning)
		return
	}
	idx := a.cmbSpeed.CurrentIndex()
	if idx < 0 || idx >= len(speedChoices) {
		idx = 0
	}
	target := speedChoices[idx]

	cur, _ := strconv.Atoi(a.cmbBaud.Text())
	if target == cur {
		a.log(fmt.Sprintf("[速率] 已经是 %d bps", target))
		return
	}

	go func() {
		a.setStatus(fmt.Sprintf("切换速率 → %d bps", target))
		a.log(fmt.Sprintf("[速率] 发送 BPS,%d（当前 %d bps）", target, cur))

		// 清掉可能的残留字节，避免把旧数据当成 BPS 的响应
		a.ser.Flush()

		resp, err := a.sendCmd(fmt.Sprintf("BPS,%d", target), 10*time.Second)
		a.log(fmt.Sprintf("> BPS,%d\r\n< %s", target, resp))
		if resp == "" || !strings.HasPrefix(resp, "OK") {
			a.log(fmt.Sprintf("[速率] 设备拒绝，err=%v", err))
			a.setStatus("速率切换失败")
			a.mw.Synchronize(func() {
				walk.MsgBox(a.mw, "切换失败",
					"设备未接受新速率：\n"+resp,
					walk.MsgBoxIconError)
			})
			return
		}

		// 手册要求：收到响应后等 50ms 再切主机速率
		time.Sleep(60 * time.Millisecond)

		if e := a.ser.SetBaud(target); e != nil {
			a.log("[速率] 主机切换失败: " + e.Error())
			a.setStatus("主机串口切换失败")
			return
		}
		a.log(fmt.Sprintf("[速率] 主机已切到 %d bps", target))
		time.Sleep(120 * time.Millisecond)
		a.ser.Flush()

		// 用 BPR 验证设备侧是否真的生效
		vresp, verr := a.ser.WriteRead("BPR", 6*time.Second)
		a.log(fmt.Sprintf("> BPR\r\n< %s", vresp))
		got := 0
		if verr == nil && len(vresp) > 5 {
			parts := strings.Split(vresp, ",")
			if len(parts) >= 2 {
				if v, e := strconv.Atoi(strings.TrimSpace(parts[1])); e == nil {
					got = v
				}
			}
		}

		a.mw.Synchronize(func() {
			a.cmbBaud.SetText(strconv.Itoa(target))
			if got == target {
				a.lblSpeed.SetText(fmt.Sprintf("当前 %d bps ✓", got))
				a.setStatus(fmt.Sprintf("已切换到 %d bps", got))
			} else if got > 0 {
				a.lblSpeed.SetText(fmt.Sprintf("设备报告 %d bps", got))
				a.setStatus(fmt.Sprintf("设备实际为 %d bps", got))
			} else {
				a.lblSpeed.SetText(fmt.Sprintf("已切 %d bps（未验证）", target))
				a.setStatus(fmt.Sprintf("已切换到 %d bps（BPR 无响应）", target))
			}
		})

		if got == target {
			saveCfgBaud(target)
			a.log(fmt.Sprintf("[速率] 验证通过 %d bps，已记住该设置", target))
		} else {
			a.log("[速率] 警告：BPR 返回值与目标不符，可能切换失败")
		}
	}()
}

// applyCfgBaud 启动时把记忆的波特率反映到界面下拉框
func (a *App) applyCfgBaud() {
	v := loadCfgBaud()
	if v <= 0 || v == 38400 {
		return
	}
	idx := 0
	for i, s := range speedChoices {
		if s == v {
			idx = i
			break
		}
	}
	a.cmbSpeed.SetCurrentIndex(idx)
	a.cmbBaud.SetText(strconv.Itoa(v))
	a.lblSpeed.SetText(fmt.Sprintf("记忆设置 %d bps", v))
	a.log(fmt.Sprintf("[速率] 读取记忆设置 %d bps（若探头重新上电，需改回 38400）", v))
}
