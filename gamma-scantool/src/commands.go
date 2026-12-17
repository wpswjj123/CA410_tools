package main

// 标准命令流 & 常用指令。
//
// 这个文件解决的问题：
//   1. 探头有"状态残留"——上一次测波形会把测量模式切到 FCS,2（波形）+ MMS,2（仅闪烁），
//      之后再测亮度，MES,1 回的是闪烁数据，里面没有 CIE-x / CIE-y / 亮度 三个字段，
//      表现就是"测完波形就再也测不了亮度"。
//      对策：测亮度前强制 FCS,0,0 + MMS,0 把模式掰回来（见 bright.go 的 lvSteps），
//      并且这里提供一键「掰回亮度模式」的最小复位流，出问题随时手动救。
//   2. 现场排查需要看到完整的命令与应答，所以把常用指令做成面板，点一下就能发。

import (
	"fmt"
	"strings"
	"time"

	"github.com/lxn/walk"

	"gammatool/internal/core"
)

// ============================================================ 标准命令流

// flowDef 一条标准命令流
type flowDef struct {
	Name string
	Desc string
	// build 在运行时按当前界面参数生成命令序列
	build func(b *Bright, c measCfg) []step
}

func (b *Bright) flows() []flowDef {
	return []flowDef{
		{
			Name: "① 测亮度标准流（FMA + 同时测量）",
			Desc: "把探头掰回 FMA 模式并同时测量，之后 MES,1 的应答第 4/5/6 段才是 CIE-x / CIE-y / 亮度。\n" +
				"这是「测完波形测不了亮度」的解药——关键是开头那两条 FCS,0,0 + MMS,0。",
			build: func(b *Bright, c measCfg) []step {
				ss := b.lvSteps(c)
				if c.zrc {
					ss = append(ss, step{"零点校准", "ZRC", 30 * time.Second, true})
				}
				return ss
			},
		},
		{
			Name: "② 测波形标准流（波形 + 仅闪烁）",
			Desc: "切到波形测量模式 + 仅闪烁，并下发波形条件（点数/组间隔/自动设定）。\n" +
				"走完这条流之后必须再走 ① 或 ③ 才能测亮度。",
			build: func(b *Bright, c measCfg) []step {
				ss := b.waveSteps(c)
				if c.zrc {
					ss = append(ss, step{"零点校准", "ZRC", 30 * time.Second, true})
				}
				return ss
			},
		},
		{
			Name: "③ 掰回亮度模式（最小复位）",
			Desc: "只发必需的三条：COM,1 + FCS,0,0 + MMS,0。\n" +
				"不动同步、不动校准通道、不做零点校准，最快把探头从波形模式拉回可测亮度状态。\n" +
				"测亮度报「取不到亮度 / 字段不对」时先点这个。",
			build: func(b *Bright, c measCfg) []step {
				return []step{
					{"1/3 进入远程", "COM,1", 5 * time.Second, false},
					{"2/3 切回 FMA 模式", "FCS,0,0", 5 * time.Second, false},
					{"3/3 同时测量", "MMS,0", 5 * time.Second, false},
				}
			},
		},
		{
			Name: "④ 通信与状态检查",
			Desc: "不改任何测量条件，只读设备信息：序列号、当前状态、波形条件。\n" +
				"连不上或数据异常时先用它确认串口通不通、探头认不认。",
			build: func(b *Bright, c measCfg) []step {
				return []step{
					{"1/5 进入远程", "COM,1", 5 * time.Second, false},
					{"2/5 序列号", "IDO,1", 5 * time.Second, true},
					{"3/5 全部状态", "STR,0", 8 * time.Second, true},
					{"4/5 波形条件", "WCR,0", 8 * time.Second, true},
					{"5/5 退出远程", "COM,0", 5 * time.Second, true},
				}
			},
		},
		{
			Name: "⑤ 温和复位（RST + 重连）",
			Desc: "先 COM,0 退出远程，再 RST 初始化探头，再 COM,1 重连。\n" +
				"探头状态乱了、或者前面命令被判 ER10 时用这个。RST 后探头需要几秒重启通信。",
			build: func(b *Bright, c measCfg) []step {
				return []step{
					{"1/3 退出远程", "COM,0", 5 * time.Second, true},
					{"2/3 初始化探头", "RST", 10 * time.Second, true},
					{"3/3 重新进入远程", "COM,1", 8 * time.Second, false},
				}
			},
		},
	}
}

// FlowNames 给下拉框用的名字列表
func FlowNames() []string {
	// 这里不依赖 b，直接列出与 flows() 一致的顺序
	return []string{
		"① 测亮度标准流（FMA + 同时测量）",
		"② 测波形标准流（波形 + 仅闪烁）",
		"③ 掰回亮度模式（最小复位）",
		"④ 通信与状态检查",
		"⑤ 温和复位（RST + 重连）",
	}
}

// pickFlow 按下拉索引取命令流
func (b *Bright) pickFlow() *flowDef {
	fs := b.flows()
	idx := 0
	if b.cmbFlow != nil {
		idx = b.cmbFlow.CurrentIndex()
	}
	if idx < 0 || idx >= len(fs) {
		idx = 0
	}
	return &fs[idx]
}

// onShowFlow 把选中命令流的完整命令打印到日志（不发送）
func (b *Bright) onShowFlow() {
	f := b.pickFlow()
	c := b.snapshot()
	steps := f.build(b, c)
	var sb strings.Builder
	fmt.Fprintf(&sb, "【%s】共 %d 条：\r\n", f.Name, len(steps))
	for i, st := range steps {
		soft := ""
		if st.soft {
			soft = "  (可选)"
		}
		fmt.Fprintf(&sb, "  %2d. %-14s 超时%v%s\r\n", i+1, st.cmd, st.to, soft)
	}
	if d := strings.TrimSpace(f.Desc); d != "" {
		sb.WriteString(strings.ReplaceAll(d, "\n", "\r\n"))
		sb.WriteString("\r\n")
	}
	b.logRaw(sb.String())
}

// onRunFlow 执行选中命令流
func (b *Bright) onRunFlow() {
	if !b.a.serOpen() {
		walk.MsgBox(b.a.mw, "提示", "请先打开串口", walk.MsgBoxIconWarning)
		return
	}
	if b.a.running.Load() {
		walk.MsgBox(b.a.mw, "提示", "「灰阶扫描」页正在扫描，请先停止它", walk.MsgBoxIconWarning)
		return
	}
	if !b.busy.CompareAndSwap(false, true) {
		return
	}
	b.stopFlag.Store(false)
	b.setBusyUI(true)

	f := b.pickFlow()
	c := b.snapshot()
	stopOnErr := true
	if b.chkFlowStopOnErr != nil {
		stopOnErr = b.chkFlowStopOnErr.Checked()
	}

	go func() {
		defer func() {
			if p := recover(); p != nil {
				b.logf("[错误] 命令流异常中止：%v", p)
			}
			b.busy.Store(false)
			b.setBusyUI(false)
		}()

		ser := b.a.currentSerial()
		if ser == nil {
			b.logf("[错误] 串口未打开")
			return
		}

		b.logf("——— 执行命令流：%s ———", f.Name)
		b.resetSetup() // 手动改过条件，缓存作废

		steps := f.build(b, c)
		for i, st := range steps {
			if b.stopFlag.Load() {
				b.logf("[命令流] 已中断（第 %d 条前）", i+1)
				return
			}
			b.logf("[%d/%d] %s", i+1, len(steps), st.desc)
			if _, ok := b.sendStepSoft(ser, st.cmd, st.to, st.soft); !ok {
				if stopOnErr {
					b.logf("[命令流] 第 %d 条失败，已按「遇错中止」停止", i+1)
					return
				}
				b.logf("[命令流] 第 %d 条失败，继续", i+1)
			}
			// ZRC 期间探头在零点校准，不能紧接着发命令
			if strings.EqualFold(strings.TrimSpace(st.cmd), "ZRC") {
				b.logf("[命令流] ZRC 零点校准，等待 4 秒…")
				time.Sleep(4 * time.Second)
			} else {
				time.Sleep(60 * time.Millisecond)
			}
		}
		b.logf("——— 命令流执行完成：%s ———", f.Name)
	}()
}

// ============================================================ 常用指令

// preset 一条常用指令
type preset struct {
	Label string
	Cmd   string
}

// presets 常用指令表。顺序按使用频率排，现场最常用的几条放前面。
func presets() []preset {
	return []preset{
		{"MES,1 测一次", "MES,1"},
		{"MES,2 测量(含 XYZ)", "MES,2"},
		{"COM,1 进入远程", "COM,1"},
		{"COM,0 退出远程", "COM,0"},
		{"FCS,0,0 FMA + XYZ（测亮度用）", "FCS,0,0"},
		{"FCS,2,0 波形 + XYZ", "FCS,2,0"},
		{"MMS,0 同时测量", "MMS,0"},
		{"MMS,1 仅测色彩", "MMS,1"},
		{"MMS,2 仅测闪烁", "MMS,2"},
		{"OPR,1 测量项目", "OPR,1"},
		{"MDS,0 显示模式", "MDS,0"},
		{"LUS,1 亮度单位", "LUS,1"},
		{"MCH,0 校准通道 00", "MCH,0"},
		{"SCS,4,60 内部同步 60Hz", "SCS,4,60.00"},
		{"SCS,4,120 内部同步 120Hz", "SCS,4,120.00"},
		{"SCS,3 通用同步", "SCS,3"},
		{"WCS,0,0,10,1,1 波形1024点 Y(亮度)", "WCS,0,0,10,1,1"},
		{"WCS,0,0,10,1,0 波形1024点 X", "WCS,0,0,10,1,0"},
		{"WCS,0,0,10,1,2 波形1024点 Z", "WCS,0,0,10,1,2"},
		{"WCR,0 查波形条件", "WCR,0"},
		{"WDR,0 取组数", "WDR,0"},
		{"WDR,1 取第 1 组波形", "WDR,1"},
		{"ZRC 零点校准（等 4 秒）", "ZRC"},
		{"IDO,1 序列号", "IDO,1"},
		{"STR,0 全部状态", "STR,0"},
		{"RST 初始化探头", "RST"},
	}
}

// PresetLabels 下拉框显示用的标签
func PresetLabels() []string {
	ps := presets()
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Label)
	}
	return out
}

// onPresetPicked 选中后把命令填进手动命令框，用户还能改
func (b *Bright) onPresetPicked() {
	if b.cmbPreset == nil || b.lnCmd == nil {
		return
	}
	idx := b.cmbPreset.CurrentIndex()
	ps := presets()
	if idx < 0 || idx >= len(ps) {
		return
	}
	b.lnCmd.SetText(ps[idx].Cmd)
	b.lnCmd.SetFocus()
}

// onSendPreset 直接发送下拉框选中的那条（不改手动框）
func (b *Bright) onSendPreset() {
	if b.cmbPreset == nil {
		return
	}
	idx := b.cmbPreset.CurrentIndex()
	ps := presets()
	if idx < 0 || idx >= len(ps) {
		walk.MsgBox(b.a.mw, "提示", "请先在「常用指令」里选一条", walk.MsgBoxIconWarning)
		return
	}
	b.sendRaw(ps[idx].Cmd)
}

// sendRaw 发一条手动/预设命令，走独立 goroutine，不占用 busy 标志，
// 这样即使测量跑完了也能随时发一条命令看看探头状态。
func (b *Bright) sendRaw(cmd string) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return
	}
	if !b.a.serOpen() {
		walk.MsgBox(b.a.mw, "提示", "请先打开串口", walk.MsgBoxIconWarning)
		return
	}
	ser := b.a.currentSerial()
	if ser == nil {
		return
	}
	go func() {
		to := 10 * time.Second
		// WDR 取波形数据可能要几秒，MES 更久
		switch {
		case strings.HasPrefix(strings.ToUpper(cmd), "MES"):
			to = 60 * time.Second
		case strings.HasPrefix(strings.ToUpper(cmd), "WDR"):
			to = 30 * time.Second
		case strings.HasPrefix(strings.ToUpper(cmd), "ZRC"), strings.HasPrefix(strings.ToUpper(cmd), "RST"):
			to = 30 * time.Second
		}
		resp, err := ser.WriteRead(cmd, to)
		if err != nil && resp == "" {
			b.logf("> %s\r\n  ✗ %v", cmd, err)
			return
		}
		b.logf("> %s", cmd)
		if resp != "" {
			b.logf("< %s", resp)
		}
		if !core.IsAccepted(core.FirstField(resp)) {
			b.logf("  ✗ 返回非 OK（%s）", core.FirstField(resp))
		}
	}()
}

// onClearLog 清空日志区
func (b *Bright) onClearLog() {
	if b.teLog != nil {
		b.teLog.SetText("")
	}
}
