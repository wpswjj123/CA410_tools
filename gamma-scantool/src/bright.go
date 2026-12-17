package main

// 第二个标签页：亮度测量 / 亮度波形 / CA-410 基本设置。
//
// 与「灰阶扫描」页共用同一个串口句柄（App.getSerial），
// 避免两页各开一个 COM 口互相抢占。

import (
	"fmt"
	"image/png"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"

	"gammatool/internal/core"
)

type Bright struct {
	a *App

	// 串口与线路
	cmbPort    *walk.ComboBox
	btnRefresh *walk.PushButton
	cmbBaud    *walk.ComboBox
	cmbData    *walk.ComboBox
	cmbParity  *walk.ComboBox
	cmbStop    *walk.ComboBox
	chkFlow    *walk.CheckBox
	btnOpen    *walk.PushButton
	lblSer     *walk.Label

	// 测量条件
	cmbSync     *walk.ComboBox
	lnFreq      *walk.LineEdit
	cmbSensor   *walk.ComboBox
	cmbWaveCh   *walk.ComboBox
	cmbChan     *walk.ComboBox
	cmbPoints   *walk.ComboBox
	cmbInterval *walk.ComboBox
	chkAuto     *walk.CheckBox
	chkZRC      *walk.CheckBox
	chkSkip     *walk.CheckBox

	// 显示
	lnR, lnG, lnB *walk.LineEdit
	lnAPL         *walk.LineEdit
	chkShow       *walk.CheckBox

	// 操作
	btnLv   *walk.PushButton
	btnWave *walk.PushButton
	btnStop *walk.PushButton
	btnCsv  *walk.PushButton
	btnPng  *walk.PushButton
	btnCopy *walk.PushButton
	lnCmd   *walk.LineEdit
	btnCmd  *walk.PushButton

	// 标准命令流 & 常用指令
	cmbFlow        *walk.ComboBox
	btnFlow        *walk.PushButton
	btnFlowShow    *walk.PushButton
	chkFlowStopOnErr *walk.CheckBox
	cmbPreset      *walk.ComboBox
	btnPresetSend  *walk.PushButton
	btnClearLog    *walk.PushButton

	// 读数
	lblLv   *walk.Label
	lblXY   *walk.Label
	lblWave *walk.Label
	canvas  *walk.CustomWidget
	teLog   *walk.TextEdit

	// 状态（仅 UI 线程与测量 goroutine 间通过 Synchronize 交换）
	wave     []float64
	freq     float64
	exp      int
	waveChNm string
	stat     core.WaveStat
	statText string
	busy     atomic.Bool
	stopFlag atomic.Bool

	// 上次成功的测量条件，用于「条件没变就跳过」
	setupMu   sync.Mutex
	setupKey  string
	setupOK   bool
	setupText string
}

// step 一条要发的初始化/设置命令
type step struct {
	desc string
	cmd  string
	to   time.Duration
	// soft = true 表示这条命令被仪器拒绝也只记警告、不中止流程。
	// 用于那些"有更好、没有也能测"的辅助命令（如各家固件不一定支持的 FSC/MDS/LUS），
	// 以及进入远程模式前的复位命令 COM,0。
	soft bool
}

// measCfg 一次测量用到的全部界面参数快照。
// 测量跑在后台 goroutine，绝对不能直接读 walk 控件（跨线程碰窗口会卡死或崩），
// 所以开始时先在 UI 线程把参数全部抄下来，后面只认这份快照。
type measCfg struct {
	syncIdx   int
	freq      string
	sensorIdx int
	waveCh    int
	chanIdx   int
	pointsIdx int
	interval  string
	auto      bool
	zrc       bool
	skip      bool
	showColor bool
	r, g, bl  byte
	apl       float64
}

// snapshot 在 UI 线程抓一份当前界面参数
func (b *Bright) snapshot() measCfg {
	var c measCfg
	b.a.uiSync(func() {
		c.syncIdx = b.cmbSync.CurrentIndex()
		c.freq = strings.TrimSpace(b.lnFreq.Text())
		if c.freq == "" {
			c.freq = "60.00"
		}
		if v, err := strconv.ParseFloat(c.freq, 64); err != nil || v <= 0 {
			c.freq = "60.00"
		}
		c.sensorIdx = b.cmbSensor.CurrentIndex()
		c.waveCh = b.cmbWaveCh.CurrentIndex()
		if c.waveCh < 0 || c.waveCh > 2 {
			c.waveCh = 1 // 默认 1-Y（亮度）
		}
		c.chanIdx = atoiOr(b.cmbChan.Text(), 0)
		c.pointsIdx = b.cmbPoints.CurrentIndex()
		c.interval = strings.TrimSpace(b.cmbInterval.Text())
		c.auto = b.chkAuto.Checked()
		c.zrc = b.chkZRC.Checked()
		c.skip = b.chkSkip.Checked()
		c.showColor = b.chkShow.Checked()
		c.r = byte(clamp255(atoiOr(b.lnR.Text(), 255)))
		c.g = byte(clamp255(atoiOr(b.lnG.Text(), 255)))
		c.bl = byte(clamp255(atoiOr(b.lnB.Text(), 255)))
		c.apl = atofOr(b.lnAPL.Text(), 1.0)
		if c.apl <= 0 || c.apl > 1.5 {
			c.apl = 1.0
		}
	}, 5*time.Second)
	if c.chanIdx < 0 {
		c.chanIdx = 0
	}
	return c
}

// ---------------------------------------------------------------- 界面

func (b *Bright) page(a *App) TabPage {
	b.a = a
	ports := ListPorts()
	if len(ports) == 0 {
		ports = []string{"COM3"}
	}
	return TabPage{
		Title:  "亮度 / 波形",
		Layout: VBox{Margins: Margins{Left: 10, Top: 10, Right: 10, Bottom: 10}, Spacing: 8},
		Children: []Widget{
			// ---------------- 基本设置：串口与线路 ----------------
			GroupBox{
				Title:  "CA-410 基本设置 · 串口与线路",
				Layout: VBox{Margins: Margins{Left: 10, Top: 8, Right: 10, Bottom: 8}, Spacing: 6},
				Children: []Widget{
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 6},
						Children: []Widget{
							Label{Text: "端口"},
							ComboBox{AssignTo: &b.cmbPort, Model: ports, CurrentIndex: 0, MinSize: Size{90, 0}},
							PushButton{AssignTo: &b.btnRefresh, Text: "刷新", MinSize: Size{52, 0}, OnClicked: b.onRefresh},
							Label{Text: "波特率"},
							ComboBox{AssignTo: &b.cmbBaud, Model: []string{"38400", "57600", "115200", "230400", "9600"}, CurrentIndex: 0, MinSize: Size{86, 0}},
							Label{Text: "数据位"},
							ComboBox{AssignTo: &b.cmbData, Model: []string{"8", "7"}, CurrentIndex: 0, MinSize: Size{46, 0}},
							Label{Text: "校验"},
							ComboBox{AssignTo: &b.cmbParity, Model: []string{"none", "even", "odd"}, CurrentIndex: 0, MinSize: Size{70, 0}},
							Label{Text: "停止位"},
							ComboBox{AssignTo: &b.cmbStop, Model: []string{"1", "2"}, CurrentIndex: 0, MinSize: Size{46, 0}},
							CheckBox{AssignTo: &b.chkFlow, Text: "硬件流控"},
							HSpacer{},
							PushButton{AssignTo: &b.btnOpen, Text: "打开串口", MinSize: Size{90, 0}, OnClicked: b.onOpen},
							Label{AssignTo: &b.lblSer, Text: "未打开", MinSize: Size{150, 0}},
						},
					},
				},
			},

			// ---------------- 基本设置：测量条件 ----------------
			GroupBox{
				Title:  "CA-410 基本设置 · 测量条件（改完直接点测量即生效）",
				Layout: Grid{Columns: 6, Spacing: 6},
				Children: []Widget{
					Label{Text: "同步模式"},
					ComboBox{AssignTo: &b.cmbSync, Model: []string{"4-INTERNAL", "3-UNIVERSAL", "0-NTSC", "1-PAL", "2-EXTERNAL", "5-MANUAL"}, CurrentIndex: 0, MinSize: Size{110, 0}},
					Label{Text: "频率Hz"},
					LineEdit{AssignTo: &b.lnFreq, Text: "60.00", MinSize: Size{64, 0}},
					Label{Text: "探测器"},
					ComboBox{AssignTo: &b.cmbSensor, Model: []string{"0-XYZ", "1-Flicker"}, CurrentIndex: 0, MinSize: Size{96, 0}},
					Label{Text: "校准通道"},
					ComboBox{AssignTo: &b.cmbChan, Model: []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}, CurrentIndex: 0, MinSize: Size{50, 0}},

					Label{Text: "波形点数"},
					ComboBox{AssignTo: &b.cmbPoints, Model: []string{"6-64", "7-128", "8-256", "9-512", "10-1024", "11-2048", "12-4096"}, CurrentIndex: 4, MinSize: Size{100, 0}},
					Label{Text: "组间隔"},
					ComboBox{AssignTo: &b.cmbInterval, Model: []string{"1", "2", "3", "4", "5", "10", "20", "50"}, CurrentIndex: 0, MinSize: Size{60, 0}},
					Label{Text: "波形通道"},
					ComboBox{AssignTo: &b.cmbWaveCh, Model: []string{"0-X", "1-Y(亮度)", "2-Z"}, CurrentIndex: 1, MinSize: Size{100, 0}},
					CheckBox{AssignTo: &b.chkAuto, Text: "自动设定"},
					CheckBox{AssignTo: &b.chkZRC, Text: "先零点校准"},
					CheckBox{AssignTo: &b.chkSkip, Text: "条件没变就跳过设置", Checked: true},
				},
			},

			// ---------------- 显示画面 & 测量 ----------------
			GroupBox{
				Title:  "显示画面 & 测量",
				Layout: HBox{Margins: Margins{Left: 10, Top: 8, Right: 10, Bottom: 8}, Spacing: 6},
				Children: []Widget{
					Label{Text: "R"},
					LineEdit{AssignTo: &b.lnR, Text: "255", MinSize: Size{48, 0}},
					Label{Text: "G"},
					LineEdit{AssignTo: &b.lnG, Text: "255", MinSize: Size{48, 0}},
					Label{Text: "B"},
					LineEdit{AssignTo: &b.lnB, Text: "255", MinSize: Size{48, 0}},
					Label{Text: "APL"},
					LineEdit{AssignTo: &b.lnAPL, Text: "1", MinSize: Size{48, 0}},
					CheckBox{AssignTo: &b.chkShow, Text: "全屏铺色", Checked: true},
					Label{Text: ""},
					PushButton{AssignTo: &b.btnLv, Text: "▶ 测亮度", MinSize: Size{100, 32}, OnClicked: b.onMeasureLv},
					PushButton{AssignTo: &b.btnWave, Text: "▶ 测亮度波形", MinSize: Size{120, 32}, OnClicked: b.onMeasureWave},
					PushButton{AssignTo: &b.btnStop, Text: "停止", MinSize: Size{64, 32}, Enabled: false, OnClicked: b.onStop},
				},
			},

			// ---------------- 读数 ----------------
			Composite{
				Layout: HBox{MarginsZero: true, Spacing: 12},
				Children: []Widget{
					Label{AssignTo: &b.lblLv, Text: "亮度 —", Font: Font{Family: "Microsoft YaHei UI", PointSize: 14, Bold: true}, MinSize: Size{220, 0}},
					Label{AssignTo: &b.lblXY, Text: "CIE-x —    CIE-y —", Font: Font{Family: "Microsoft YaHei UI", PointSize: 11}, MinSize: Size{280, 0}},
					HSpacer{},
					PushButton{AssignTo: &b.btnCsv, Text: "导出CSV", MinSize: Size{80, 0}, OnClicked: b.onExportCsv},
					PushButton{AssignTo: &b.btnPng, Text: "存图", MinSize: Size{60, 0}, OnClicked: b.onSavePng},
					PushButton{AssignTo: &b.btnCopy, Text: "复制", MinSize: Size{60, 0}, OnClicked: b.onCopy},
				},
			},
			Label{AssignTo: &b.lblWave, Text: "尚无波形数据", MinSize: Size{300, 0}},

			CustomWidget{
				AssignTo:            &b.canvas,
				ClearsBackground:    true,
				InvalidatesOnResize: true,
				Paint: func(c *walk.Canvas, update walk.Rectangle) error {
					b.paint(c)
					return nil
				},
				StretchFactor: 2,
				MinSize:       Size{400, 200},
			},

			// ---------------- 标准命令流 + 常用指令 ----------------
			GroupBox{
				Title:  "标准命令流 & 常用指令",
				Layout: VBox{Margins: Margins{Left: 10, Top: 8, Right: 10, Bottom: 8}, Spacing: 6},
				Children: []Widget{
					// 标准命令流：一键把探头掰回测亮度状态，或走一遍波形流程
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 6},
						Children: []Widget{
							Label{Text: "标准命令流"},
							ComboBox{
								AssignTo:     &b.cmbFlow,
								Model:        FlowNames(),
								CurrentIndex: 0,
								MinSize:      Size{240, 0},
							},
							PushButton{AssignTo: &b.btnFlow, Text: "▶ 执行命令流", MinSize: Size{120, 0}, OnClicked: b.onRunFlow},
							PushButton{AssignTo: &b.btnFlowShow, Text: "查看命令", MinSize: Size{90, 0}, OnClicked: b.onShowFlow},
							HSpacer{},
							CheckBox{AssignTo: &b.chkFlowStopOnErr, Text: "遇错中止", Checked: true},
						},
					},

					// 常用单条指令：下拉选中 + 发送，或者直接手打
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 6},
						Children: []Widget{
							Label{Text: "常用指令"},
							ComboBox{
								AssignTo:     &b.cmbPreset,
								Model:        PresetLabels(),
								CurrentIndex: -1,
								MinSize:      Size{230, 0},
								OnCurrentIndexChanged: b.onPresetPicked,
							},
							PushButton{AssignTo: &b.btnPresetSend, Text: "发送选中", MinSize: Size{90, 0}, OnClicked: b.onSendPreset},
						},
					},

					// 手动命令：任意文本
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 6},
						Children: []Widget{
							Label{Text: "手动命令"},
							LineEdit{AssignTo: &b.lnCmd, MinSize: Size{200, 0}, StretchFactor: 1,
								OnKeyDown: func(key walk.Key) {
									if key == walk.KeyReturn {
										b.onSendCmd()
									}
								}},
							PushButton{AssignTo: &b.btnCmd, Text: "发送", MinSize: Size{64, 0}, OnClicked: b.onSendCmd},
							PushButton{AssignTo: &b.btnClearLog, Text: "清日志", MinSize: Size{70, 0}, OnClicked: b.onClearLog},
						},
					},
				},
			},

			TextEdit{AssignTo: &b.teLog, ReadOnly: true, VScroll: true, MinSize: Size{0, 130}},
		},
	}
}

// ---------------------------------------------------------------- 小工具

func (b *Bright) logf(format string, args ...interface{}) {
	msg := fmt.Sprintf(format, args...)
	b.a.ui(func() {
		if b.teLog != nil {
			b.teLog.AppendText(msg + "\r\n")
		}
	})
}

// logRaw 原样写入日志（调用方自带换行），用于整段命令流预览
func (b *Bright) logRaw(s string) {
	b.a.ui(func() {
		if b.teLog != nil {
			b.teLog.AppendText(s)
		}
	})
}

func (b *Bright) lineCfg() LineCfg {
	baud, _ := strconv.Atoi(strings.TrimSpace(b.cmbBaud.Text()))
	if baud <= 0 {
		baud = 38400
	}
	db, _ := strconv.Atoi(b.cmbData.Text())
	if db != 7 {
		db = 8
	}
	sb, _ := strconv.Atoi(b.cmbStop.Text())
	if sb != 2 {
		sb = 1
	}
	par := strings.ToLower(strings.TrimSpace(b.cmbParity.Text()))
	if par == "" {
		par = "none"
	}
	return LineCfg{Baud: baud, DataBits: db, Parity: par, StopBits: sb, Flow: b.chkFlow.Checked()}
}

func (b *Bright) onRefresh() {
	ports := ListPorts()
	if len(ports) == 0 {
		ports = []string{"COM3"}
	}
	b.cmbPort.SetModel(ports)
	b.cmbPort.SetCurrentIndex(0)
	b.logf("[端口] 发现 %d 个：%v", len(ports), ports)
}

// onOpen 打开/关闭串口（走 App 的共享句柄）
func (b *Bright) onOpen() {
	if b.a.serOpen() {
		b.a.closeSerial()
		b.lblSer.SetText("未打开")
		b.btnOpen.SetText("打开串口")
		b.resetSetup()
		b.logf("[串口] 已关闭")
		return
	}
	port := strings.TrimSpace(b.cmbPort.Text())
	if port == "" {
		walk.MsgBox(b.a.mw, "提示", "请先选择端口", walk.MsgBoxIconWarning)
		return
	}
	cfg := b.lineCfg()
	s, err := b.a.getSerial(port, cfg)
	if err != nil {
		b.logf("[错误] 打开串口失败：%v", err)
		walk.MsgBox(b.a.mw, "打开失败", err.Error(), walk.MsgBoxIconError)
		return
	}
	_ = s
	b.lblSer.SetText(port + " " + cfg.String())
	b.btnOpen.SetText("关闭串口")
	b.logf("[串口] 已打开 %s %s", port, cfg.String())
}

func (b *Bright) resetSetup() {
	b.setupMu.Lock()
	b.setupOK = false
	b.setupKey = ""
	b.setupMu.Unlock()
}

func (b *Bright) onStop() {
	if !b.busy.Load() {
		return
	}
	b.stopFlag.Store(true)
	b.logf("[测量] 已请求停止")
}

func (b *Bright) onSendCmd() {
	cmd := strings.TrimSpace(b.lnCmd.Text())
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
		resp, err := ser.WriteRead(cmd, 5*time.Second)
		if err != nil && resp == "" {
			b.logf("> %s\r\n  ✗ %v", cmd, err)
			return
		}
		b.logf("> %s\r\n< %s", cmd, resp)
	}()
}

// ---------------------------------------------------------------- 测量入口

func (b *Bright) onMeasureLv() {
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
	go func() {
		defer func() {
			if p := recover(); p != nil {
				b.logf("[错误] 测量异常中止：%v", p)
			}
			b.busy.Store(false)
			b.setBusyUI(false)
		}()
		b.runMeasureLv()
	}()
}

func (b *Bright) onMeasureWave() {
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
	go func() {
		defer func() {
			if p := recover(); p != nil {
				b.logf("[错误] 测量异常中止：%v", p)
			}
			b.busy.Store(false)
			b.setBusyUI(false)
		}()
		b.runMeasureWave()
	}()
}

func (b *Bright) setBusyUI(busy bool) {
	b.a.ui(func() {
		b.btnLv.SetEnabled(!busy)
		b.btnWave.SetEnabled(!busy)
		b.btnStop.SetEnabled(busy)
	})
}

// ---------------------------------------------------------------- 公共步骤

// showColor 按需打开全屏纯色窗口铺色，返回窗口供事后关闭
func (b *Bright) showColor(c measCfg) *scanWindow {
	if !c.showColor {
		return nil
	}
	var sw *scanWindow
	var werr error
	ok := b.a.uiSync(func() {
		sw, werr = newScanWindow(b.a.mw, c.apl)
	}, 8*time.Second)
	if !ok || werr != nil {
		b.logf("[画面] 全屏窗口创建失败：%v", werr)
		if sw != nil {
			b.a.ui(func() { sw.close() })
		}
		return nil
	}
	b.a.uiSync(func() { sw.setColor(c.r, c.g, c.bl) }, 3*time.Second)
	time.Sleep(400 * time.Millisecond)
	return sw
}

func (b *Bright) closeColor(sw *scanWindow) {
	if sw == nil {
		return
	}
	b.a.uiSync(func() { sw.close() }, 3*time.Second)
}

// leaveRemote 让设备退出远程模式，回到可再次设置的状态。
// 测量流程用 defer 调它：正常结束、中途 return、panic 都会执行。
// 不做这一步，探头会一直停在远程模式，下次发 COM,1 直接回 ER10，
// 表现就是"第一次能测，后面怎么都测不了"。
func (b *Bright) leaveRemote(ser *Serial) {
	if ser == nil {
		return
	}
	if _, err := ser.WriteRead("COM,0", 5*time.Second); err != nil {
		// 退出失败不是致命错误，但要记下来，方便排查后续 ER10
		b.logf("[收尾] COM,0 退出远程无应答：%v", err)
	} else {
		b.logf("[收尾] COM,0 已退出远程模式")
	}
	// 条件缓存失效：下次测量要重新走完整设置流
	b.resetSetup()
}

// sendStep 发一条命令，要求 OK 前缀（OK00 或 OK04）
func (b *Bright) sendStep(ser *Serial, cmd string, to time.Duration) (string, bool) {
	return b.sendStepSoft(ser, cmd, to, false)
}

// sendStepSoft soft=true 时：命令被拒只记警告，仍返回 true。
// 用于 OPR/MDS/LUS 这类各家固件支持程度不一的辅助命令。
func (b *Bright) sendStepSoft(ser *Serial, cmd string, to time.Duration, soft bool) (string, bool) {
	if b.stopFlag.Load() {
		return "", false
	}
	resp, err := ser.WriteRead(cmd, to)
	if err != nil && resp == "" {
		b.logf("> %s\r\n  ✗ %v", cmd, err)
		if soft {
			b.logf("  ! %s 无应答（辅助命令，继续）", cmd)
			return "", true
		}
		return "", false
	}
	b.logf("> %s", cmd)
	if resp != "" {
		b.logf("< %s", resp)
	}
	if !core.IsAccepted(core.FirstField(resp)) {
		if soft {
			b.logf("  ! %s 未被接受（辅助命令，忽略继续）", cmd)
			return resp, true
		}
		b.logf("  ✗ %s 被拒绝", cmd)
		return resp, false
	}
	return resp, true
}

// syncCmd 同步模式命令
func (b *Bright) syncCmd(c measCfg) string {
	freq := c.freq
	switch c.syncIdx {
	case 0:
		return "SCS,4," + freq
	case 1:
		return "SCS,3"
	case 2:
		return "SCS,0"
	case 3:
		return "SCS,1"
	case 4:
		return "SCS,2"
	case 5:
		return "SCS,5," + freq
	}
	return "SCS,4," + freq
}

// lvSteps 测亮度的命令序列。
//
// 关键点：必须先 FCS,0,0 + MMS,0 把测量模式从「波形 / 仅闪烁」掰回「FMA + 同时测」。
// 否则上一次测过波形后，探头仍停在 FCS,2 + MMS,2，MES,1 回的是闪烁数据，
// 里面根本没有 CIE-x / CIE-y / 亮度 三个字段 —— 这正是"测完波形就再也测不了亮度"的原因。
//
// FCS / MMS 一定被固件支持（波形流程就在用同族命令），所以这两条能可靠地切回模式；
// 而 OPR / MDS / LUS 各家固件支持程度不一，标 soft：被拒也只记警告，不中断。
func (b *Bright) lvSteps(c measCfg) []step {
	return []step{
		// 先发一条 COM,0 把状态归零：上次测量若没正常退出远程模式，
		// 直接发 COM,1 会被判 ER10（已处于远程），整套设置就全挂了。
		// 这条是辅助性的，失败也无所谓（本来就没在远程模式）。
		{"0/9 状态归零", "COM,0", 5 * time.Second, true},
		{"1/9 进入远程", "COM,1", 5 * time.Second, false},
		{"2/9 同步", b.syncCmd(c), 5 * time.Second, false},
		{"3/9 切回 FMA 模式", "FCS,0,0", 5 * time.Second, false},
		{"4/9 同时测量", "MMS,0", 5 * time.Second, false},
		{"5/9 显示模式", "MDS,0", 5 * time.Second, true},
		{"6/9 校准通道", fmt.Sprintf("MCH,%d", c.chanIdx), 5 * time.Second, false},
		{"7/9 亮度单位", "LUS,1", 5 * time.Second, true},
		{"8/9 测量项目", "OPR,1", 5 * time.Second, true},
	}
}

// waveSteps 测波形的命令序列（波形模式 + 仅闪烁 + 波形条件）
func (b *Bright) waveSteps(c measCfg) []step {
	sensor := c.sensorIdx
	if sensor < 0 || sensor > 1 {
		sensor = 0
	}
	// 受光通道：0=X 1=Y(亮度) 2=Z。这是 WCS 的最后一个参数，决定 WDR 取回哪一路
	// 三刺激值波形。以前这里写死成 1（Y），所以只能测亮度波形。
	ch := c.waveCh
	if ch < 0 || ch > 2 {
		ch = 1
	}
	exp := 10
	if c.pointsIdx >= 0 {
		exp = 6 + c.pointsIdx
	}
	ivl := atoiOr(c.interval, 1)
	if ivl <= 0 {
		ivl = 1
	}
	auto := 0
	if c.auto {
		auto = 1
	}
	return []step{
		{"0/7 状态归零", "COM,0", 5 * time.Second, true},
		{"1/7 进入远程", "COM,1", 5 * time.Second, false},
		{"2/7 同步", b.syncCmd(c), 5 * time.Second, false},
		{"3/7 波形模式", fmt.Sprintf("FCS,2,%d", sensor), 5 * time.Second, false},
		{"4/7 仅闪烁", "MMS,2", 5 * time.Second, false},
		// 语法：WCS,<固定0>,<auto>,<点数指数>,<组间隔>,<受光通道>
		{"5/7 波形条件", fmt.Sprintf("WCS,0,%d,%d,%d,%d", auto, exp, ivl, ch), 8 * time.Second, false},
		{"6/7 校准通道", fmt.Sprintf("MCH,%d", c.chanIdx), 5 * time.Second, false},
	}
}

// setupKey 把命令序列压成一个字符串，用于「条件没变就跳过」的比对
func setupKey(mode string, steps []step) string {
	parts := make([]string, 0, len(steps)+1)
	parts = append(parts, mode)
	for _, s := range steps {
		parts = append(parts, s.cmd)
	}
	return strings.Join(parts, "|")
}

// applySetup 发送测量条件命令。条件与上次相同且勾了「跳过」时只重新进远程模式。
func (b *Bright) applySetup(ser *Serial, mode string, c measCfg) bool {
	steps := b.lvSteps(c)
	if mode == "wave" {
		steps = b.waveSteps(c)
	}
	key := setupKey(mode, steps)

	b.setupMu.Lock()
	same := c.skip && b.setupOK && b.setupKey == key
	b.setupOK = false
	b.setupMu.Unlock()

	if same {
		b.logf("[设置] 条件未变，跳过条件设置，只重新进入远程模式")
		// 上一次测量结束后可能还停在远程模式，直接 COM,1 会被判 ER10。
		// 先补一条 COM,0 归零（辅助命令，失败无所谓），再正式进入。
		b.sendStepSoft(ser, "COM,0", 5*time.Second, true)
		if _, ok := b.sendStep(ser, "COM,1", 5*time.Second); !ok {
			return false
		}
		b.setupMu.Lock()
		b.setupOK = true
		b.setupMu.Unlock()
		return true
	}

	for _, st := range steps {
		if b.stopFlag.Load() {
			return false
		}
		if _, ok := b.sendStepSoft(ser, st.cmd, st.to, st.soft); !ok {
			b.logf("  ✗ %s 失败", st.desc)
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	if c.zrc {
		b.sendStep(ser, "ZRC", 30*time.Second)
		// 原脚本 ZRC 之后固定等 4 秒，零校准期间不能发别的命令
		b.logf("[设置] ZRC 零校准，等待 4 秒…")
		time.Sleep(4 * time.Second)
	}
	b.setupMu.Lock()
	b.setupKey = key
	b.setupOK = true
	b.setupMu.Unlock()
	return true
}

// ---------------------------------------------------------------- 测亮度

func (b *Bright) runMeasureLv() {
	ser := b.a.currentSerial()
	if ser == nil {
		b.logf("[错误] 串口未打开")
		return
	}
	cfg := b.snapshot()
	b.logf("——— 测亮度开始 ———")
	sw := b.showColor(cfg)
	defer b.closeColor(sw)
	// 无论正常结束还是中途返回，都把设备退回可再次设置的状态。
	// 少这一步，下一次 COM,1 会被判 ER10（已在远程模式），整套设置直接挂掉。
	defer func() { b.leaveRemote(ser) }()

	if b.stopFlag.Load() {
		return
	}
	if !b.applySetup(ser, "lv", cfg) {
		b.logf("[失败] 条件设置未通过")
		return
	}
	resp, err := ser.WriteRead("MES,1", 10*time.Second)
	if err != nil && resp == "" {
		b.logf("> MES,1\r\n  ✗ %v", err)
		return
	}
	b.logf("> MES,1")
	b.logf("< %s", resp)
	code := core.FirstField(resp)
	if !core.IsAccepted(code) {
		b.logf("[失败] MES,1 返回 %s", code)
		return
	}
	x, y, lum, ok := parseMeasure(resp)
	if !ok || lum <= core.InvalidSentinel+1 {
		b.logf("[失败] 无法从应答取到有效亮度：%s", resp)
		return
	}
	b.a.ui(func() {
		b.lblLv.SetText(fmt.Sprintf("亮度 %.2f", lum))
		b.lblXY.SetText(fmt.Sprintf("CIE-x %.4f    CIE-y %.4f", x, y))
	})
	b.logf("[结果] 亮度=%.2f  CIE-x=%.4f  CIE-y=%.4f", lum, x, y)
}

// ---------------------------------------------------------------- 测波形

func (b *Bright) runMeasureWave() {
	ser := b.a.currentSerial()
	if ser == nil {
		b.logf("[错误] 串口未打开")
		return
	}
	cfg := b.snapshot()
	b.logf("——— 测亮度波形开始 ———")
	sw := b.showColor(cfg)
	defer b.closeColor(sw)
	defer func() { b.leaveRemote(ser) }()

	if b.stopFlag.Load() {
		return
	}
	if !b.applySetup(ser, "wave", cfg) {
		b.logf("[失败] 条件设置未通过，未执行测量")
		return
	}

	respMES, errMES := ser.WriteRead("MES,1", 180*time.Second)
	if errMES != nil && respMES == "" {
		b.logf("> MES,1\r\n  ✗ %v", errMES)
		return
	}
	b.logf("> MES,1")
	if respMES != "" {
		b.logf("< %s", respMES)
	}
	if code := core.FirstField(respMES); !core.IsAccepted(code) {
		b.logf("[失败] MES,1 返回 %s", code)
		return
	}

	// WDR,0 取组数 / 频率 / 点数指数
	r0, ok := b.sendStep(ser, "WDR,0", 20*time.Second)
	if !ok {
		b.logf("[失败] WDR,0 读取组数失败")
		return
	}
	probe, sets, freq, exp, err := core.ParseWDR0(r0)
	if err != nil {
		b.logf("[错误] %v", err)
		return
	}
	if sets <= 0 || exp <= 0 || exp > 20 {
		b.logf("[错误] 探头参数异常：组数=%d 指数=%d", sets, exp)
		return
	}
	total := 1 << exp
	perSet := total / sets
	b.logf("[信息] 探头=%s 组数=%d 采样频率=%.10fHz 点数=%d（每组 %d）", probe, sets, freq, total, perSet)

	wave := make([]float64, 0, total)
	bad := 0
	for i := 1; i <= sets; i++ {
		if b.stopFlag.Load() {
			b.logf("[测量] 已中断")
			break
		}
		r, e := ser.WriteRead(fmt.Sprintf("WDR,%d", i), 30*time.Second)
		if e != nil && r == "" {
			bad++
			continue
		}
		vals, perr := core.ParseWaveSet(r, perSet)
		if perr != nil {
			bad++
		}
		wave = append(wave, vals...)
	}
	b.logf("[取数] 完成 %d/%d 组，异常 %d 组，共 %d 点", sets-bad, sets, bad, len(wave))

	// 退出远程模式由函数入口的 defer leaveRemote 统一负责，
	// 这里不再单独发 COM,0（重复发送会让后面的流程多一次 ER）。

	if len(wave) == 0 {
		b.logf("[失败] 没有取到任何波形数据")
		return
	}
	inv := core.CountInvalid(wave)
	if inv == len(wave) {
		b.logf("[失败] 全部 %d 点均为无效值（-99999999），亮度低于可测范围", len(wave))
		return
	}
	if inv > 0 {
		b.logf("[警告] %d/%d 点为无效值（低于可测范围），结果仅供参考", inv, len(wave))
	}

	st := core.Analyze(wave, freq, exp)
	chName := waveChName(cfg.waveCh)
	statText := fmt.Sprintf(
		"通道 %s | 点数 %d | 频率 %.10f Hz | 总时长 %.3f ms | 每点 %.6f ms\n"+
			"Min %.5f  Max %.5f  Mean %.5f  P-P %.5f\n"+
			"RMS %.5f  闪烁率 %.3f %%",
		chName, st.N, freq, st.TotalMs, st.DtMs, st.Min, st.Max, st.Mean, st.PP, st.RMS, st.Flicker)

	b.a.ui(func() {
		b.wave = wave
		b.freq = freq
		b.exp = exp
		b.waveChNm = chName
		b.stat = st
		b.statText = statText
		b.lblWave.SetText(fmt.Sprintf("通道 %s | 点数 %d | P-P %.5f | 均值 %.5f | 闪烁率 %.3f%%",
			chName, st.N, st.PP, st.Mean, st.Flicker))
		if cfg.waveCh == 1 {
			b.lblLv.SetText(fmt.Sprintf("平均亮度 %.2f", st.Mean))
		} else {
			b.lblLv.SetText(fmt.Sprintf("平均 %s = %.5f", chName, st.Mean))
		}
		b.canvas.Invalidate()
	})
	b.logf("[结果]\n" + statText)
}

// ---------------------------------------------------------------- 绘图

func (b *Bright) paint(canvas *walk.Canvas) {
	bd := b.canvas.ClientBoundsPixels()
	w, h := bd.Width, bd.Height
	if w < 40 || h < 40 {
		return
	}
	bg, err := walk.NewSolidColorBrush(walk.RGB(250, 250, 250))
	if err == nil {
		_ = canvas.FillRectanglePixels(bg, bd)
		bg.Dispose()
	}
	font, _ := walk.NewFont("Segoe UI", 8, 0)
	if font != nil {
		defer font.Dispose()
	}
	if len(b.wave) == 0 {
		f2, _ := walk.NewFont("Segoe UI", 11, 0)
		if f2 != nil {
			defer f2.Dispose()
			_ = canvas.DrawTextPixels("尚未采集波形", f2, walk.RGB(150, 150, 150), bd,
				walk.TextCenter|walk.TextVCenter|walk.TextSingleLine)
		}
		return
	}

	const ml, mr, mt, mb = 78, 20, 22, 40
	pw, ph := w-ml-mr, h-mt-mb
	if pw <= 10 || ph <= 10 {
		return
	}
	min, max := b.wave[0], b.wave[0]
	for _, v := range b.wave {
		if v < min {
			min = v
		}
		if v > max {
			max = v
		}
	}
	span := max - min
	if span <= 0 {
		span = 1
		min -= 0.5
		max += 0.5
	}
	pad := span * 0.08
	min -= pad
	max += pad
	span = max - min

	gridPen, _ := walk.NewCosmeticPen(walk.PenSolid, walk.RGB(225, 228, 232))
	if gridPen != nil {
		defer gridPen.Dispose()
	}
	axisPen, _ := walk.NewCosmeticPen(walk.PenSolid, walk.RGB(140, 145, 150))
	if axisPen != nil {
		defer axisPen.Dispose()
	}
	curvePen, _ := walk.NewCosmeticPen(walk.PenSolid, walk.RGB(0, 120, 215))
	if curvePen != nil {
		defer curvePen.Dispose()
	}

	const yDiv = 5
	for i := 0; i <= yDiv; i++ {
		y := mt + ph - ph*i/yDiv
		if gridPen != nil {
			_ = canvas.DrawLinePixels(gridPen, walk.Point{X: ml, Y: y}, walk.Point{X: ml + pw, Y: y})
		}
		val := min + span*float64(i)/float64(yDiv)
		lb := walk.Rectangle{X: 0, Y: y - 9, Width: ml - 8, Height: 18}
		_ = canvas.DrawTextPixels(fmt.Sprintf("%.4f", val), font, walk.RGB(90, 95, 100), lb,
			walk.TextRight|walk.TextVCenter|walk.TextSingleLine)
	}

	const xDiv = 6
	totalMs := 0.0
	if b.freq > 0 {
		totalMs = 1000.0 / b.freq
	}
	for i := 0; i <= xDiv; i++ {
		x := ml + pw*i/xDiv
		if gridPen != nil {
			_ = canvas.DrawLinePixels(gridPen, walk.Point{X: x, Y: mt}, walk.Point{X: x, Y: mt + ph})
		}
		lb := walk.Rectangle{X: x - 45, Y: mt + ph + 4, Width: 90, Height: 18}
		_ = canvas.DrawTextPixels(fmt.Sprintf("%.2f", totalMs*float64(i)/float64(xDiv)), font,
			walk.RGB(90, 95, 100), lb, walk.TextCenter|walk.TextTop|walk.TextSingleLine)
	}

	pts := make([]walk.Point, 0, len(b.wave))
	n := len(b.wave)
	for i, v := range b.wave {
		var x int
		if n <= 1 {
			x = ml + pw/2
		} else {
			x = ml + pw*i/(n-1)
		}
		y := mt + ph - int(float64(ph)*(v-min)/span)
		pts = append(pts, walk.Point{X: x, Y: y})
	}
	if curvePen != nil && len(pts) > 1 {
		_ = canvas.DrawPolylinePixels(curvePen, pts)
	}
	if axisPen != nil {
		_ = canvas.DrawLinePixels(axisPen, walk.Point{X: ml, Y: mt}, walk.Point{X: ml, Y: mt + ph})
		_ = canvas.DrawLinePixels(axisPen, walk.Point{X: ml, Y: mt + ph}, walk.Point{X: ml + pw, Y: mt + ph})
	}
	title := b.statText
	if title == "" {
		title = fmt.Sprintf("点数 %d | 频率 %.6f Hz", len(b.wave), b.freq)
	}
	if i := strings.IndexByte(title, '\n'); i >= 0 {
		title = title[:i]
	}
	_ = canvas.DrawTextPixels(title, font, walk.RGB(40, 44, 52),
		walk.Rectangle{X: ml, Y: 2, Width: pw, Height: mt + 16}, walk.TextLeft|walk.TextTop)
}

// ---------------------------------------------------------------- 导出

func (b *Bright) onExportCsv() {
	if len(b.wave) == 0 {
		walk.MsgBox(b.a.mw, "提示", "还没有波形数据", walk.MsgBoxIconWarning)
		return
	}
	dlg := walk.FileDialog{
		Title:  "保存波形 CSV",
		Filter: "CSV 文件 (*.csv)|*.csv|所有文件 (*.*)|*.*",
	}
	ok, err := dlg.ShowSave(b.a.mw)
	if err != nil || !ok {
		return
	}
	path := dlg.FilePath
	if !strings.HasSuffix(strings.ToLower(path), ".csv") {
		path += ".csv"
	}
	var sb strings.Builder
	chName := b.waveChNm
	if chName == "" {
		chName = "Y"
	}
	fmt.Fprintf(&sb, "index,time_ms,value_%s\r\n", chName)
	dt := b.stat.DtMs
	for i, v := range b.wave {
		fmt.Fprintf(&sb, "%d,%.6f,%.7f\r\n", i+1, float64(i)*dt, v)
	}
	bom := "\ufeff"
	if err := os.WriteFile(path, []byte(bom+sb.String()), 0644); err != nil {
		walk.MsgBox(b.a.mw, "保存失败", err.Error(), walk.MsgBoxIconError)
		return
	}
	b.logf("[导出] 已保存 %s（%d 点）", path, len(b.wave))
}

func (b *Bright) onCopy() {
	if len(b.wave) == 0 {
		return
	}
	var sb strings.Builder
	for _, v := range b.wave {
		sb.WriteString(strconv.FormatFloat(v, 'f', 7, 64))
		sb.WriteString("\r\n")
	}
	if err := walk.Clipboard().SetText(sb.String()); err != nil {
		b.logf("[复制] 失败：%v", err)
		return
	}
	b.logf("[复制] 已复制 %d 个数值", len(b.wave))
}

func (b *Bright) onSavePng() {
	bd := b.canvas.ClientBoundsPixels()
	if bd.Width <= 0 || bd.Height <= 0 {
		return
	}
	bmp, err := walk.NewBitmapForDPI(walk.Size{Width: bd.Width, Height: bd.Height}, 96)
	if err != nil {
		b.logf("[存图] 创建位图失败：%v", err)
		return
	}
	defer bmp.Dispose()
	cc, err := walk.NewCanvasFromImage(bmp)
	if err != nil {
		b.logf("[存图] 获取画布失败：%v", err)
		return
	}
	b.paint(cc)
	cc.Dispose()

	dlg := walk.FileDialog{
		Title:  "保存波形图片",
		Filter: "PNG 图片 (*.png)|*.png|所有文件 (*.*)|*.*",
	}
	ok, err := dlg.ShowSave(b.a.mw)
	if err != nil || !ok {
		return
	}
	path := dlg.FilePath
	if !strings.HasSuffix(strings.ToLower(path), ".png") {
		path += ".png"
	}
	img, err := bmp.ToImage()
	if err != nil {
		b.logf("[存图] 取位图失败：%v", err)
		return
	}
	f, err := os.Create(path)
	if err != nil {
		b.logf("[存图] 创建文件失败：%v", err)
		return
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		b.logf("[存图] 编码失败：%v", err)
		return
	}
	b.logf("[存图] 已保存 %s", path)
}

// waveChName 把受光通道编号转成界面显示名
func waveChName(ch int) string {
	switch ch {
	case 0:
		return "X"
	case 2:
		return "Z"
	default:
		return "Y"
	}
}
