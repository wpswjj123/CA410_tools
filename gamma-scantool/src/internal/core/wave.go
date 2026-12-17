// Package core 的波形相关纯逻辑：WDR 应答解析、无效值统计、波形统计。
// 与平台无关，可在 Linux 下直接 go test。
package core

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// InvalidSentinel 探头在"该值无效"时填的占位值
const InvalidSentinel = -99999999.0

// FirstField 取应答的第一个字段（状态码），去掉空白与行尾
func FirstField(resp string) string {
	resp = strings.TrimSpace(resp)
	resp = strings.Trim(resp, "\r\n\x00")
	if i := strings.Index(resp, ","); i >= 0 {
		resp = resp[:i]
	}
	return strings.TrimSpace(resp)
}

// SplitFields 按逗号拆分并去空白
func SplitFields(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

// IsOK 只有 OK00 表示完全正常
func IsOK(code string) bool { return code == "OK00" }

// IsBelowRange OK04：测量执行了，但亮度低于可测范围，数据是无效占位值
func IsBelowRange(code string) bool { return code == "OK04" }

// IsAccepted 命令被接受并执行（OK00 正常 / OK04 完成但低于量程）
func IsAccepted(code string) bool { return IsOK(code) || IsBelowRange(code) }

// CountInvalid 统计一段波形里有多少个无效占位值
func CountInvalid(vals []float64) int {
	n := 0
	for _, v := range vals {
		if v <= InvalidSentinel+1 || v < -1e7 {
			n++
		}
	}
	return n
}

// ParseWDR0 解析 "OK00,P1,16,2.9296875E+00,10"
// 返回：探头名, 组数, 采样频率, 点数指数（2^exp = 总点数）
func ParseWDR0(resp string) (probe string, sets int, freq float64, exp int, err error) {
	f := SplitFields(resp)
	if len(f) < 5 {
		return "", 0, 0, 0, fmt.Errorf("WDR,0 字段不足: %q", resp)
	}
	if !IsAccepted(f[0]) {
		return "", 0, 0, 0, fmt.Errorf("WDR,0 错误码 %s", f[0])
	}
	probe = f[1]
	sets, e1 := strconv.Atoi(f[2])
	freq, e2 := strconv.ParseFloat(f[3], 64)
	exp, e3 := strconv.Atoi(f[4])
	if e1 != nil || e2 != nil || e3 != nil {
		return "", 0, 0, 0, fmt.Errorf("WDR,0 解析失败: %q", resp)
	}
	if sets <= 0 {
		return "", 0, 0, 0, fmt.Errorf("WDR,0 组数非法: %d", sets)
	}
	return probe, sets, freq, exp, nil
}

// ParseWaveSet 解析一组 "OK00,P1,<数值...>"
// expect 为期望点数，<=0 表示不校验
func ParseWaveSet(resp string, expect int) ([]float64, error) {
	f := SplitFields(resp)
	if len(f) < 2 {
		return nil, fmt.Errorf("响应过短: %q", resp)
	}
	if !IsAccepted(f[0]) {
		return nil, fmt.Errorf("错误码 %s", f[0])
	}
	vals := make([]float64, 0, expect)
	for _, s := range f[2:] {
		if s == "" {
			continue
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			continue
		}
		vals = append(vals, v)
	}
	if expect > 0 && len(vals) != expect {
		return vals, fmt.Errorf("点数不符：期望 %d 实际 %d", expect, len(vals))
	}
	return vals, nil
}

// WaveStat 波形统计结果
type WaveStat struct {
	N       int
	Min     float64
	Max     float64
	Mean    float64
	PP      float64 // 峰峰值
	RMS     float64
	Flicker float64 // 闪烁率 % = (max-min)/(max+min)*100
	DtMs    float64 // 每点时间间隔
	TotalMs float64 // 一帧总时长
	Freq    float64 // 刷新频率 Hz
}

// Analyze 统计一段波形。freq 为刷新频率，exp 为点数指数（2^exp=一帧总点数）
func Analyze(vals []float64, freq float64, exp int) WaveStat {
	st := WaveStat{N: len(vals), Freq: freq}
	if len(vals) == 0 {
		return st
	}
	total := math.Pow(2, float64(exp))
	if freq > 0 && total > 0 {
		st.TotalMs = 1000.0 / freq
		st.DtMs = st.TotalMs / total
	}
	st.Min, st.Max = vals[0], vals[0]
	var sum, sumSq float64
	for _, v := range vals {
		if v < st.Min {
			st.Min = v
		}
		if v > st.Max {
			st.Max = v
		}
		sum += v
		sumSq += v * v
	}
	st.Mean = sum / float64(len(vals))
	st.PP = st.Max - st.Min
	st.RMS = math.Sqrt(sumSq / float64(len(vals)))
	if den := st.Max + st.Min; den != 0 {
		st.Flicker = st.PP / den * 100
	}
	return st
}
