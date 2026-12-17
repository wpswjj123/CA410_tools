package main

import (
	"os"
	"path/filepath"
	"time"
)

// watchMode 常驻监视模式：等待触发文件出现 → 测量 → 落盘 → 写状态
// 用于 UIS 这类无法调用外部程序的沙箱环境，以文件作为 IPC 通道。
//
// 目录约定（--dir 指定）：
//   go.txt      由外部写入，出现即触发一次测量
//   status.txt  本程序写入：RUNNING | OK | ERR:<code>
//   wave.csv    测量成功后写入波形数据
//   run.log     每次测量的详细日志
func watchMode(args []string) int {
	dir := "."
	for i := 0; i < len(args); i++ {
		a := args[i]
		if (a == "--dir" || a == "/dir") && i+1 < len(args) {
			dir = args[i+1]
			i++
		}
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}

	goFile := filepath.Join(dir, "go.txt")
	statusFile := filepath.Join(dir, "status.txt")
	csvFile := filepath.Join(dir, "wave.csv")
	logFile := filepath.Join(dir, "run.log")

	setStatus := func(s string) {
		_ = os.WriteFile(statusFile, []byte(s), 0644)
	}

	// 清理残留状态，避免外部误判
	_ = os.Remove(goFile)
	setStatus("IDLE")

	// 从原始参数里剔掉 --watch / --dir，其余透传给 runAuto
	passArgs := make([]string, 0, len(args)+8)
	skipNext := false
	for _, a := range args {
		if skipNext {
			skipNext = false
			continue
		}
		la := a
		if la == "--watch" || la == "/watch" {
			continue
		}
		if la == "--dir" || la == "/dir" {
			skipNext = true
			continue
		}
		passArgs = append(passArgs, a)
	}
	// 强制覆盖输入输出路径
	passArgs = append(passArgs, "--out", csvFile, "--log", logFile)

	for {
		if _, err := os.Stat(goFile); err == nil {
			_ = os.Remove(goFile)
			_ = os.Remove(csvFile)
			setStatus("RUNNING")
			code := runAuto(passArgs)
			if code == 0 {
				setStatus("OK")
			} else {
				setStatus("ERR:" + itoa(code))
			}
			// 触发文件撤销后短暂静默，避免重复触发
			time.Sleep(300 * time.Millisecond)
			continue
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
