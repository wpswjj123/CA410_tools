package main

import (
	"sort"

	"ca410tool/internal/proto"
)

// ---------------- CA-410 协议层：转调 internal/proto ----------------
// 纯协议逻辑放在 internal/proto 里（不依赖 GUI/串口），
// 这样能在任何平台上跑单元测试。这里只做转调与别名，保持既有调用点不变。

type WaveStat = proto.WaveStat
type XYZResult = proto.XYZResult

var (
	SplitFields  = proto.SplitFields
	FirstField   = proto.FirstField
	IsOK         = proto.IsOK
	IsBelowRange = proto.IsBelowRange
	IsAccepted   = proto.IsAccepted
	CountInvalid = proto.CountInvalid
	ParseWDR0    = proto.ParseWDR0
	ParseWaveSet = proto.ParseWaveSet
	Analyze      = proto.Analyze
	ToCSV        = proto.ToCSV
	ParseCIE     = proto.ParseCIE
	DeriveXYZ    = proto.DeriveXYZ
	ToCSVXYZ     = proto.ToCSVXYZ
)

// InvalidSentinel 探头表示"该值无效"的占位值
const InvalidSentinel = proto.InvalidSentinel

// firstField 兼容旧调用名
func firstField(resp string) string { return proto.FirstField(resp) }

// ---------------- 通用小工具 ----------------

// 快捷命令模板
type CmdTemplate struct {
	Name string
	Cmd  string
}

var PresetCmds = []CmdTemplate{
	{"COM,1 建立通信", "COM,1"},
	{"COM,0 断开", "COM,0"},
	{"SCS,4,60 INTERNAL 60Hz", "SCS,4,60.00"},
	{"SCS,4,120 INTERNAL 120Hz", "SCS,4,120.00"},
	{"SCS,3 UNIVERSAL", "SCS,3"},
	{"FCS,2,0 波形+XYZ", "FCS,2,0"},
	{"FCS,0,0 FMA+XYZ", "FCS,0,0"},
	{"FCS,1,0 JEITA+XYZ", "FCS,1,0"},
	{"MMS,0 同时测", "MMS,0"},
	{"MMS,1 仅色彩", "MMS,1"},
	{"MMS,2 仅闪烁", "MMS,2"},
	{"WCS 波形1024点-Y(亮度)", "WCS,0,0,10,1,1"},
	{"WCS 波形1024点-X", "WCS,0,0,10,1,0"},
	{"WCS 波形1024点-Z", "WCS,0,0,10,1,2"},
	{"WCR,0 查波形条件", "WCR,0"},
	{"ZRC 零点校准", "ZRC"},
	{"MES,1 测量", "MES,1"},
	{"MES,2 测量(含XYZ)", "MES,2"},
	{"WDR,0 取组数", "WDR,0"},
	{"MCH,0 校准通道00", "MCH,0"},
	{"IDO,1 序列号", "IDO,1"},
	{"STR,0 全部状态", "STR,0"},
	{"RST 初始化", "RST"},
}

func SortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
