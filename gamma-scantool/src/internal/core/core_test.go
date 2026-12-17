package core

import "testing"

func TestPoints(t *testing.T) {
	cases := []struct {
		name                            string
		sr, sg, sb, tr, tg, tb, maxGray int
		want                            int
	}{
		{"0..255 step10", 0, 0, 0, 10, 10, 10, 255, 26},   // 到 250 共 26 点
		{"0..250 step10", 0, 0, 0, 10, 10, 10, 250, 26},   // 正好整除
		{"step 0 all", 0, 0, 0, 0, 0, 0, 255, 0},          // 防死循环
		{"start > max", 200, 200, 200, 10, 10, 10, 100, 0},
	}
	for _, c := range cases {
		if got := Points(c.sr, c.sg, c.sb, c.tr, c.tg, c.tb, c.maxGray); got != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
	}
}

func TestClamp255(t *testing.T) {
	if Clamp255(-10) != 0 {
		t.Error("neg")
	}
	if Clamp255(300) != 255 {
		t.Error(">255")
	}
	if Clamp255(128) != 128 {
		t.Error("pass")
	}
}

func TestParseMeasure(t *testing.T) {
	// 正常
	if x, y, l, ok := ParseMeasure("OK,1,2,0.3123,0.3298,120.55"); !ok ||
		x != 0.3123 || y != 0.3298 || l != 120.55 {
		t.Errorf("normal parse failed: %v %v %v %v", x, y, l, ok)
	}
	// 带 \r\n
	if _, _, l, ok := ParseMeasure("OK,1,2,0.31,0.33,99.5\r\n"); !ok || l != 99.5 {
		t.Error("crlf strip failed")
	}
	// 各种无效输入 —— 关键：绝不能 panic，绝不能误判为有效
	bad := []string{"", "  ", "garbage", "OK,1,2", "OK,1,2,x,y,z", "OK,1,2,0.31,0.33", ",,,,,,"}
	for _, b := range bad {
		if _, _, _, ok := ParseMeasure(b); ok {
			t.Errorf("should be invalid: %q", b)
		}
	}
}
