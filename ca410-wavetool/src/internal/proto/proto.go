// Package proto 只包含 CA-410 的纯协议逻辑：响应解析、错误码判定、统计、CSV。
// 刻意不依赖任何 GUI/串口代码，这样可以在任何平台上直接跑单元测试。
package proto

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ---------------- 错误码判定 ----------------

// IsOK 严格成功：只有 OK00 表示完全正常
func IsOK(code string) bool { return code == "OK00" }

// IsBelowRange OK04：测量确实执行了，但亮度低于可测范围，
// 波形数据会填 -99999999 这类无效占位值。
// 这不算通信失败，不能整条判死；但取到的数据必须校验后才能用。
func IsBelowRange(code string) bool { return code == "OK04" }

// IsAccepted 命令是否被设备接受并执行（OK00 正常 / OK04 完成但低于量程）
func IsAccepted(code string) bool { return IsOK(code) || IsBelowRange(code) }

// InvalidSentinel 探头表示"该值无效"的占位值
const InvalidSentinel = -99999999.0

// CountInvalid 统计一段波形里有多少个无效占位值
func CountInvalid(vals []float64) int {
	n := 0
	for _, v := range vals {
		// 用容差比较，避免浮点误差导致漏判
		if v <= InvalidSentinel+1 || v < -1e7 {
			n++
		}
	}
	return n
}

// FirstField 取响应里的第一个字段（也就是状态码），去掉空白与行尾。
// 响应形如 "OK00,P1,..." 或 "OK04,P1,0,-99999999,..."
func FirstField(resp string) string {
	resp = strings.TrimSpace(resp)
	resp = strings.Trim(resp, "\r\n\x00")
	if i := strings.Index(resp, ","); i >= 0 {
		resp = resp[:i]
	}
	return strings.TrimSpace(resp)
}

// ---------------- 响应解析 ----------------

// SplitFields 按逗号拆，去空白
func SplitFields(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

// ParseWDR0 解析 "OK00,P1,16,2.9296875E+00,10"
func ParseWDR0(resp string) (probe string, sets int, freq float64, exp int, err error) {
	f := SplitFields(resp)
	if len(f) < 5 {
		return "", 0, 0, 0, fmt.Errorf("WDR,0 字段不足: %q", resp)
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

// ParseWaveSet 解析某一组 "OK00,P1,<数值...>"
// expect: 期望点数（每组点数），用于校验；<=0 表示不校验
func ParseWaveSet(resp string, expect int) ([]float64, error) {
	f := SplitFields(resp)
	if len(f) < 2 {
		return nil, fmt.Errorf("响应过短: %q", resp)
	}
	// OK04（低于可测范围）也要能解析：数据本身是 -99999999 占位值，
	// 由调用方统一做有效性校验，不能在这里当通信失败丢弃。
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

// ---------------- 波形统计 ----------------

type WaveStat struct {
	N       int
	Min     float64
	Max     float64
	Mean    float64
	PP      float64 // 峰峰值
	RMS     float64
	Flicker float64 // 闪烁率 % = (max-min)/(max+min)*100
	DtMs    float64 // 每点时间间隔
	TotalMs float64
	Freq    float64 // 采样/刷新频率（Hz）
}

// Valid 统计是否基于有效数据（存在无效占位值时不应直接采信）
func (st WaveStat) Valid() bool { return st.N > 0 }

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
	den := st.Max + st.Min
	if den != 0 {
		st.Flicker = st.PP / den * 100
	}
	return st
}

// ToCSV 生成 index,time_ms,value
func ToCSV(vals []float64, dtMs float64) string {
	var b strings.Builder
	b.WriteString("index,time_ms,value\r\n")
	for i, v := range vals {
		fmt.Fprintf(&b, "%d,%.6f,%.7f\r\n", i+1, float64(i)*dtMs, v)
	}
	return b.String()
}

// ---------------- 静态测量：CIE + 三刺激值 ----------------

// XYZResult 一次静态（非波形）测量的结果。
// 波形模式回答的是「某一路值随时间怎么变」；这里回答的是「此刻 X/Y/Z 各是多少」。
type XYZResult struct {
	Code  string  // 设备状态码：OK00 正常 / OK04 低于可测范围
	Probe string  // 探头标识，如 P1
	Lv    float64 // 亮度（数值上等于 Y）
	CIE_x float64
	CIE_y float64
	X     float64
	Y     float64
	Z     float64
	Raw   string // 原始应答，出问题时能直接对账
}

// Invalid 亮度是否落在无效占位值上
func (r XYZResult) Invalid() bool {
	return r.Lv <= InvalidSentinel+1 || r.Lv < -1e7
}

// ParseCIE 解析常规测量应答里的 CIE-x / CIE-y / 亮度。
// 应答形如 "OK00,P1,0,0.3123,0.3298,120.55,..."：第 4/5/6 段是这三个值。
// 取值位置与 UIS 现场脚本 data_process 完全一致（parts[3]/[4]/[5]），
// 所以这里解析出来的数就是操作员在 UIS 里看到的那个数。
func ParseCIE(resp string) (code, probe string, x, y, lv float64, ok bool) {
	f := SplitFields(resp)
	if len(f) < 6 {
		return "", "", 0, 0, 0, false
	}
	code, probe = f[0], f[1]
	vx, e1 := strconv.ParseFloat(f[3], 64)
	vy, e2 := strconv.ParseFloat(f[4], 64)
	vl, e3 := strconv.ParseFloat(f[5], 64)
	if e1 != nil || e2 != nil || e3 != nil {
		return code, probe, 0, 0, 0, false
	}
	return code, probe, vx, vy, vl, true
}

// DeriveXYZ 由色度坐标 + 亮度换算三刺激值：
//
//	Y = Lv,  X = Lv*x/y,  Z = Lv*(1-x-y)/y
//
// 这是色度学里 xyY 与 XYZ 的标准换算关系，不依赖探头能否直接输出 XYZ，
// 因此结果可预期、可复算。y<=0 或亮度<=0 视为无效。
func DeriveXYZ(x, y, lv float64) (X, Y, Z float64, ok bool) {
	if y <= 0 || lv <= 0 {
		return 0, 0, 0, false
	}
	X = lv * x / y
	Y = lv
	Z = lv * (1 - x - y) / y
	if math.IsNaN(X) || math.IsNaN(Z) || math.IsInf(X, 0) || math.IsInf(Z, 0) {
		return 0, 0, 0, false
	}
	return X, Y, Z, true
}

// ToCSVXYZ 生成 key,value 形式的 CSV，一行一个量，便于 UIS/Excel 直接读取。
func ToCSVXYZ(r XYZResult) string {
	var b strings.Builder
	b.WriteString("key,value\r\n")
	fmt.Fprintf(&b, "code,%s\r\n", r.Code)
	fmt.Fprintf(&b, "probe,%s\r\n", r.Probe)
	fmt.Fprintf(&b, "X,%.6f\r\n", r.X)
	fmt.Fprintf(&b, "Y,%.6f\r\n", r.Y)
	fmt.Fprintf(&b, "Z,%.6f\r\n", r.Z)
	fmt.Fprintf(&b, "x,%.6f\r\n", r.CIE_x)
	fmt.Fprintf(&b, "y,%.6f\r\n", r.CIE_y)
	fmt.Fprintf(&b, "Lv,%.6f\r\n", r.Lv)
	fmt.Fprintf(&b, "raw,%q\r\n", strings.TrimSpace(r.Raw))
	return b.String()
}
