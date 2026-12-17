package proto

import (
	"strings"
	"testing"
)

// OK04 是"测量完成但低于可测范围"，必须被接受，不能判成通信失败
func TestIsAccepted(t *testing.T) {
	cases := []struct {
		code string
		want bool
	}{
		{"OK00", true},
		{"OK04", true},
		{"ER10", false},
		{"ER", false},
		{"", false},
		{"OK", false},
		{"OK05", false},
	}
	for _, c := range cases {
		if got := IsAccepted(c.code); got != c.want {
			t.Errorf("IsAccepted(%q) = %v, want %v", c.code, got, c.want)
		}
	}
}

func TestIsOKStrict(t *testing.T) {
	if !IsOK("OK00") {
		t.Error("OK00 应为成功")
	}
	if IsOK("OK04") {
		t.Error("OK04 不应算严格成功")
	}
}

func TestFirstField(t *testing.T) {
	cases := map[string]string{
		"OK00,P1,16,2.9,10":         "OK00",
		"OK04,P1,0,-99999999,+0.07": "OK04",
		"ER10":                      "ER10",
		"  OK00  ":                  "OK00",
		"OK00\r\n":                  "OK00",
		"OK00\x00":                  "OK00",
	}
	for in, want := range cases {
		if got := FirstField(in); got != want {
			t.Errorf("FirstField(%q) = %q, want %q", in, got, want)
		}
	}
}

// 核心：低亮度时整段是 -99999999 占位值，必须被识别出来
func TestCountInvalidAllSentinel(t *testing.T) {
	wave := []float64{-99999999, -99999999, -99999999}
	if got := CountInvalid(wave); got != 3 {
		t.Errorf("全部占位值应计 3，得到 %d", got)
	}
}

func TestCountInvalidNormal(t *testing.T) {
	wave := []float64{12.5, 13.1, 12.9, 0.07}
	if got := CountInvalid(wave); got != 0 {
		t.Errorf("正常数据不应计为无效，得到 %d", got)
	}
}

func TestCountInvalidMixed(t *testing.T) {
	wave := []float64{12.5, -99999999, 12.9}
	if got := CountInvalid(wave); got != 1 {
		t.Errorf("混合数据应计 1，得到 %d", got)
	}
}

// 低亮度下 WDR 也回 OK04，波形必须仍能解析出来（占位值由上层校验）
func TestParseWaveSetAcceptsOK04(t *testing.T) {
	resp := "OK04,P1,-99999999,-99999999,-99999999"
	vals, err := ParseWaveSet(resp, 3)
	if err != nil {
		t.Fatalf("OK04 响应应能解析，报错: %v", err)
	}
	if len(vals) != 3 {
		t.Fatalf("应解析出 3 个值，得到 %d", len(vals))
	}
	if CountInvalid(vals) != 3 {
		t.Error("解析出的占位值应被识别为无效")
	}
}

func TestParseWaveSetRejectsER(t *testing.T) {
	if _, err := ParseWaveSet("ER10,P1", 3); err == nil {
		t.Fatal("ER10 应被拒绝")
	}
}

func TestParseWaveSetNormal(t *testing.T) {
	vals, err := ParseWaveSet("OK00,P1,1.5,2.5,3.5", 3)
	if err != nil {
		t.Fatalf("正常响应不应报错: %v", err)
	}
	if len(vals) != 3 || vals[0] != 1.5 {
		t.Errorf("解析结果不对: %v", vals)
	}
}

// 真实报错那一行必须能被正确拆解
func TestRealOK04MESLine(t *testing.T) {
	resp := "OK04,P1,0,-99999999,-99999999,-99999999,+0.07,-99999999"
	if !IsAccepted(FirstField(resp)) {
		t.Fatal("这条真实响应必须被接受，否则低亮度测不了")
	}
	if IsOK(FirstField(resp)) {
		t.Fatal("OK04 不应算严格成功")
	}
}

// ---------------- 静态 XYZ 测量 ----------------

func TestParseCIE(t *testing.T) {
	// 正常：字段 4/5/6 是 CIE-x / CIE-y / 亮度
	code, probe, x, y, lv, ok := ParseCIE("OK00,P1,0,0.3123,0.3298,120.55,1,2")
	if !ok || code != "OK00" || probe != "P1" {
		t.Fatalf("正常应答应能解析: %v %v %v %v %v %v", code, probe, x, y, lv, ok)
	}
	if x != 0.3123 || y != 0.3298 || lv != 120.55 {
		t.Errorf("取值不对: x=%v y=%v lv=%v", x, y, lv)
	}

	// 低亮度：亮度是 -99999999 占位值，但字段本身仍可解析
	_, _, _, _, lv2, ok2 := ParseCIE("OK04,P1,0,-99999999,-99999999,-99999999,+0.07,-99999999")
	if !ok2 {
		t.Fatal("OK04 行的字段结构正常，应可解析（由调用方判无效）")
	}
	if lv2 > InvalidSentinel+1 {
		t.Errorf("应识别为无效占位值，得到 %v", lv2)
	}

	// 各种畸形输入不能 panic、不能误判为有效
	for _, bad := range []string{"", "OK00", "OK00,P1", "garbage", "OK00,P1,0,0.31,0.33", "OK00,P1,0,x,y,z"} {
		if _, _, _, _, _, ok := ParseCIE(bad); ok {
			t.Errorf("不该解析成功: %q", bad)
		}
	}
}

func TestDeriveXYZ(t *testing.T) {
	// 等能白点 x=y=0.3333, 亮度 100 → X≈Z≈100, Y=100
	X, Y, Z, ok := DeriveXYZ(0.3333, 0.3333, 100)
	if !ok {
		t.Fatal("正常输入应成立")
	}
	if Y != 100 {
		t.Errorf("Y 应等于亮度，得到 %v", Y)
	}
	if X < 99.9 || X > 100.1 || Z < 99.9 || Z > 100.1 {
		t.Errorf("等能白换算不对: X=%v Z=%v", X, Z)
	}
	// 恒等式 X+Y+Z = Lv/y 必须成立
	X2, Y2, Z2, _ := DeriveXYZ(0.3123, 0.3298, 120.55)
	sum := X2 + Y2 + Z2
	if d := sum - 120.55/0.3298; d > 1e-6 || d < -1e-6 {
		t.Errorf("X+Y+Z 应等于 Lv/y，差 %v", d)
	}
	// 非法输入
	for _, c := range [][3]float64{{0.3, 0, 100}, {0.3, 0.3, 0}, {0.3, 0.3, -5}} {
		if _, _, _, ok := DeriveXYZ(c[0], c[1], c[2]); ok {
			t.Errorf("非法输入不该成立: %v", c)
		}
	}
}

func TestToCSVXYZ(t *testing.T) {
	r := XYZResult{Code: "OK00", Probe: "P1", Lv: 120.5, CIE_x: 0.3123, CIE_y: 0.3298, X: 114.1, Y: 120.5, Z: 130.9, Raw: "OK00,P1,0,0.3123,0.3298,120.5"}
	s := ToCSVXYZ(r)
	for _, want := range []string{"key,value", "code,OK00", "probe,P1", "X,114.100000", "Y,120.500000", "Z,130.900000", "Lv,120.500000"} {
		if !strings.Contains(s, want) {
			t.Errorf("CSV 缺少 %q:\n%s", want, s)
		}
	}
}
