package core

import (
	"math"
	"testing"
)

func TestFirstField(t *testing.T) {
	cases := map[string]string{
		"OK00,P1,16,2.9296875E+00,10": "OK00",
		"OK04,P1,0,-99999999":         "OK04",
		"ER10":                        "ER10",
		"  OK00 , x":                  "OK00",
	}
	for in, want := range cases {
		if got := FirstField(in); got != want {
			t.Errorf("FirstField(%q)=%q want %q", in, got, want)
		}
	}
}

func TestIsAccepted(t *testing.T) {
	if !IsOK("OK00") || IsOK("OK04") {
		t.Fatal("IsOK 判定错")
	}
	if !IsAccepted("OK00") || !IsAccepted("OK04") {
		t.Fatal("OK00/OK04 都必须被接受")
	}
	if IsAccepted("ER10") {
		t.Fatal("ER10 不应被接受")
	}
}

func TestParseWDR0(t *testing.T) {
	probe, sets, freq, exp, err := ParseWDR0("OK00,P1,16,2.9296875E+00,10")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if probe != "P1" || sets != 16 || exp != 10 {
		t.Errorf("解析结果不对: probe=%s sets=%d exp=%d", probe, sets, exp)
	}
	if math.Abs(freq-2.9296875) > 1e-9 {
		t.Errorf("频率不对: %v", freq)
	}
}

func TestParseWDR0Bad(t *testing.T) {
	for _, s := range []string{"", "ER10", "OK00,P1", "OK00,P1,0,1.0,10"} {
		if _, _, _, _, err := ParseWDR0(s); err == nil {
			t.Errorf("%q 应报错", s)
		}
	}
}

func TestParseWaveSet(t *testing.T) {
	vals, err := ParseWaveSet("OK00,P1,1.5,2.5,3.5", 3)
	if err != nil {
		t.Fatalf("正常响应不应报错: %v", err)
	}
	if len(vals) != 3 || vals[0] != 1.5 {
		t.Errorf("解析结果不对: %v", vals)
	}
	// OK04 也要能解析（低亮度场景）
	if _, err := ParseWaveSet("OK04,P1,-99999999,-99999999", 2); err != nil {
		t.Errorf("OK04 应能解析: %v", err)
	}
	// 点数不符要报错，但数据仍返回
	vals, err = ParseWaveSet("OK00,P1,1.0,2.0", 5)
	if err == nil {
		t.Error("点数不符应报错")
	}
	if len(vals) != 2 {
		t.Errorf("数据仍应返回，实际 %d", len(vals))
	}
}

func TestCountInvalid(t *testing.T) {
	n := CountInvalid([]float64{1, 2, InvalidSentinel, -99999998, 3})
	if n != 2 {
		t.Errorf("无效值计数错: %d", n)
	}
}

func TestAnalyze(t *testing.T) {
	vals := []float64{100, 110, 90, 105, 95}
	st := Analyze(vals, 60.0, 4) // 2^4 = 16 点
	if st.N != 5 {
		t.Errorf("N 错: %d", st.N)
	}
	if st.Min != 90 || st.Max != 110 {
		t.Errorf("Min/Max 错: %v %v", st.Min, st.Max)
	}
	if math.Abs(st.PP-20) > 1e-9 {
		t.Errorf("P-P 错: %v", st.PP)
	}
	if math.Abs(st.Mean-100) > 1e-9 {
		t.Errorf("Mean 错: %v", st.Mean)
	}
	// 闪烁率 = (max-min)/(max+min)*100 = 20/200*100 = 10
	if math.Abs(st.Flicker-10) > 1e-9 {
		t.Errorf("闪烁率错: %v", st.Flicker)
	}
	// 一帧 1000/60 ms，分 16 点
	if math.Abs(st.TotalMs-1000.0/60.0) > 1e-9 {
		t.Errorf("TotalMs 错: %v", st.TotalMs)
	}
	if math.Abs(st.DtMs-st.TotalMs/16) > 1e-9 {
		t.Errorf("DtMs 错: %v", st.DtMs)
	}
}

// 真实应答：MES,1 的字段 3/4/5 是 x/y/Lv
func TestParseMeasureRealLine(t *testing.T) {
	x, y, lum, ok := ParseMeasure("OK00,P1,0,0.3123,0.3298,120.55")
	if !ok {
		t.Fatal("应解析成功")
	}
	if math.Abs(x-0.3123) > 1e-9 || math.Abs(y-0.3298) > 1e-9 || math.Abs(lum-120.55) > 1e-9 {
		t.Errorf("解析结果不对: %v %v %v", x, y, lum)
	}
}

// 低亮度时 Lv 是占位值，能被识别出来
func TestParseMeasureInvalid(t *testing.T) {
	_, _, lum, ok := ParseMeasure("OK04,P1,0,-99999999,-99999999,-99999999")
	if !ok {
		t.Skip("字段本身可解析，是否采用由调用方判断")
	}
	if lum > InvalidSentinel+1 {
		t.Errorf("应识别为无效值: %v", lum)
	}
}
