// Package core 存放与平台无关的纯计算逻辑，便于在 Linux 下直接 go test 验证。
package core

import (
	"strconv"
	"strings"
)

// MaxInt 返回最大值
func MaxInt(v ...int) int {
	if len(v) == 0 {
		return 0
	}
	m := v[0]
	for _, x := range v[1:] {
		if x > m {
			m = x
		}
	}
	return m
}

// Clamp255 把灰度钳到 0..255
func Clamp255(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

// Points 计算扫描点数：while max(r,g,b) <= maxGray
func Points(startR, startG, startB, stepR, stepG, stepB, maxGray int) int {
	if stepR <= 0 && stepG <= 0 && stepB <= 0 {
		return 0
	}
	r, g, b := startR, startG, startB
	n := 0
	for MaxInt(r, g, b) <= maxGray {
		n++
		r += stepR
		g += stepG
		b += stepB
		if n > 100000 { // 防御：参数异常时不至于跑飞
			break
		}
	}
	return n
}

// ParseMeasure 解析仪器应答 "...x,y,lum"，取第 4/5/6 段（下标 3/4/5）。
// 与原始 Python 脚本 data_process 的判定保持一致：
// 必须含逗号且至少 6 段，且三段都能转成数字，否则视为无效。
func ParseMeasure(resp string) (x, y, lum float64, ok bool) {
	resp = strings.TrimSpace(resp)
	if resp == "" || !strings.Contains(resp, ",") {
		return 0, 0, 0, false
	}
	parts := strings.Split(resp, ",")
	if len(parts) < 6 {
		return 0, 0, 0, false
	}
	var err error
	if x, err = strconv.ParseFloat(strings.TrimSpace(parts[3]), 64); err != nil {
		return 0, 0, 0, false
	}
	if y, err = strconv.ParseFloat(strings.TrimSpace(parts[4]), 64); err != nil {
		return 0, 0, 0, false
	}
	if lum, err = strconv.ParseFloat(strings.TrimSpace(parts[5]), 64); err != nil {
		return 0, 0, 0, false
	}
	return x, y, lum, true
}
