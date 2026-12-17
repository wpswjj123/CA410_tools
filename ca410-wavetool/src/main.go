package main

import (
	"fmt"
	"image/png"
	"math"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"

	"ca410tool/internal/measgen"
)

type App struct {
	mw *walk.MainWindow

	// 串口
	cmbPort    *walk.ComboBox
	cmbBaud    *walk.ComboBox
	cmbData    *walk.ComboBox
	cmbParity  *walk.ComboBox
	cmbStop    *walk.ComboBox
	chkFlow    *walk.CheckBox
	chkRTS     *walk.CheckBox
	btnOpen    *walk.PushButton
	btnRefresh *walk.PushButton

	// 手动命令
	cmbPreset *walk.ComboBox
	lnCmd     *walk.LineEdit
	btnSend   *walk.PushButton
	chkLoop   *walk.CheckBox
	lnPeriod  *walk.LineEdit
	btnLoop   *walk.PushButton

	// 波形
	cmbSyncMode *walk.ComboBox
	lnFreq      *walk.LineEdit
	cmbSensor   *walk.ComboBox
	cmbChan     *walk.ComboBox
	cmbWaveCh   *walk.ComboBox
	cmbPoints   *walk.ComboBox
	cmbInterval *walk.ComboBox
	chkAuto     *walk.CheckBox
	chkZRC      *walk.CheckBox
	chkOverlay  *walk.CheckBox
	btnMeasureXYZ *walk.PushButton
	lblXYZ      *walk.Label
	btnMeasure  *walk.PushButton
	btnStop     *walk.PushButton
	btnExport   *walk.PushButton
	btnCopy     *walk.PushButton
	btnSaveBmp  *walk.PushButton

	canvas *walk.CustomWidget
	logTE  *walk.TextEdit
	status *walk.Label

	// 状态
	ser        *Serial
	busyFlag   int32 // 原子：1=正在测量。跨 goroutine 读写，禁止直接当普通 bool 用
	stopFlag   bool
	wave       []float64
	freq       float64
	exp        int
	lastStat   WaveStat
	lastXYZ    XYZResult
	lastMode   string // "wave" | "xyz"：决定「导出CSV / 复制数据」导出哪一份
	statText   string
	loopOn     bool
	loopPeriod time.Duration

	// 测量代号 + 结果快照
	// 每次测量分配唯一代号，结果按代号发布；远程请求只能取「自己这一轮」的结果，
	// 拿不到就报错 —— 绝不允许回退到上一次的旧波形。
	hub *measgen.Hub[measResult]

	// 远程控制（UIS 通过 TCP 触发）
	remoteLn   net.Listener
	remoteDir  string
	remotePort string
	remoteMu   sync.Mutex
	remoteSeq  sync.Mutex

	// 远程控制界面控件
	lnRemoteAddr *walk.LineEdit
	lnRemoteDir  *walk.LineEdit
	btnRemoteDir *walk.PushButton
	btnRemote    *walk.PushButton
	lblRemote    *walk.Label
	lnLocalIPs   *walk.LineEdit
	btnCopyIP    *walk.PushButton
	btnRefreshIP *walk.PushButton

	// 通信速率
	cmbSpeed *walk.ComboBox
	btnSpeed *walk.PushButton
	lblSpeed *walk.Label

	// 测量条件缓存：参数没变就不重发 SCS/FCS/MMS/WCS/MCH
	chkSkipSetup *walk.CheckBox
	chkNoWait    *walk.CheckBox
	setupMu      sync.Mutex
	setupValid   bool
	setupMode    string

	// 日志缓冲（异步批量刷新，避免高频日志拖垮界面）
	logBuf   strings.Builder
	logMu    sync.Mutex
	logStop  chan struct{}
	logChars int
	setupScs string
	setupFcs string
	setupMms string
	setupWcs string
	setupMch string
}

// ============================================================ 启动 UI
func runGUI() {
	runtime.LockOSThread()
	app := &App{}
	if err := app.build(); err != nil {
		walk.MsgBox(nil, "启动失败", err.Error(), walk.MsgBoxIconError)
		return
	}
	app.mw.Run()
}

func (a *App) build() error {
	if a.hub == nil {
		a.hub = measgen.New[measResult]()
	}
	ports := ListPorts()
	portList := []string{}
	for _, p := range ports {
		portList = append(portList, p)
	}

	portItems := []string{}
	portList2 := portList
	if len(portList2) == 0 {
		portList2 = []string{"COM3"}
	}
	portItems = portList2

	baudItems := []string{"38400", "115200", "57600", "9600", "230400"}
	dataItems := []string{"7", "8"}
	parItems := []string{"even", "none", "odd"}
	stopItems := []string{"2", "1"}
	syncItems := []string{"4-INTERNAL", "3-UNIVERSAL", "0-NTSC", "1-PAL", "2-EXTERNAL", "5-MANUAL"}
	sensItems := []string{"0-XYZ", "1-Flicker"}
	chanItems := []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}
	waveChItems := []string{"0-X", "1-Y(亮度)", "2-Z"}
	pointItems := []string{"6-64", "7-128", "8-256", "9-512", "10-1024", "11-2048", "12-4096", "13-8192", "14-16384", "15-32768"}
	ivlItems := []string{"1", "2", "3", "4", "5", "10", "20", "50", "100"}

	presetItems := []string{}
	for _, pc := range PresetCmds {
		presetItems = append(presetItems, pc.Name)
	}
	presetItems = append([]string{"-- 选择快捷命令 --"}, presetItems...)

	err := MainWindow{
		AssignTo: &a.mw,
		Title:    "CA-410 串口工具  v1.3（波形 / XYZ）",
		Size:     Size{1180, 820},
		MinSize:  Size{980, 700},
		Layout:   VBox{Margins: Margins{Left: 8, Top: 8, Right: 8, Bottom: 8}},
		Children: []Widget{
			// ---------------- 串口栏 ----------------
			Composite{
				Layout: HBox{MarginsZero: true, Spacing: 6},
				Children: []Widget{
					Label{Text: "端口"},
					ComboBox{AssignTo: &a.cmbPort, Model: portItems, CurrentIndex: 0, MinSize: Size{90, 0}},
					PushButton{AssignTo: &a.btnRefresh, Text: "刷新", MinSize: Size{56, 0}, OnClicked: a.onRefresh},
					Label{Text: "波特率"},
					ComboBox{AssignTo: &a.cmbBaud, Model: baudItems, CurrentIndex: 0, MinSize: Size{90, 0}},
					Label{Text: "数据位"},
					ComboBox{AssignTo: &a.cmbData, Model: dataItems, CurrentIndex: 0, MinSize: Size{56, 0}},
					Label{Text: "校验"},
					ComboBox{AssignTo: &a.cmbParity, Model: parItems, CurrentIndex: 0, MinSize: Size{70, 0}},
					Label{Text: "停止位"},
					ComboBox{AssignTo: &a.cmbStop, Model: stopItems, CurrentIndex: 0, MinSize: Size{56, 0}},
					CheckBox{AssignTo: &a.chkFlow, Text: "硬件流控 RTS/CTS", Checked: false},
					HSpacer{},
					CheckBox{AssignTo: &a.chkRTS, Text: "RTS 高", Enabled: false, Checked: true, OnCheckedChanged: a.onRTS},
					PushButton{AssignTo: &a.btnOpen, Text: "打开串口", MinSize: Size{96, 0}, OnClicked: a.onOpen},
				},
			},
			// ---------------- 手动命令 ----------------
			Composite{
				Layout: HBox{MarginsZero: true, Spacing: 6},
				Children: []Widget{
					ComboBox{AssignTo: &a.cmbPreset, Model: presetItems, CurrentIndex: 0,
						MinSize: Size{240, 0}, OnCurrentIndexChanged: a.onPreset},
					LineEdit{AssignTo: &a.lnCmd, MinSize: Size{200, 0}, StretchFactor: 1,
						OnKeyDown: a.onCmdKey},
					PushButton{AssignTo: &a.btnSend, Text: "发送", MinSize: Size{72, 0}, OnClicked: a.onSend},
					CheckBox{AssignTo: &a.chkLoop, Text: "定时"},
					LineEdit{AssignTo: &a.lnPeriod, Text: "1000", MinSize: Size{60, 0}},
					Label{Text: "ms"},
					PushButton{AssignTo: &a.btnLoop, Text: "循环", MinSize: Size{72, 0}, OnClicked: a.onLoop},
				},
			},
			// ---------------- 主体 ----------------
			Composite{
				Layout:        HBox{MarginsZero: true, Spacing: 8},
				StretchFactor: 1,
				Children: []Widget{
					// 左：波形
					Composite{
						Layout:        VBox{MarginsZero: true, Spacing: 4},
						StretchFactor: 3,
						Children: []Widget{
							Composite{
								Layout: HBox{MarginsZero: true, Spacing: 6},
								Children: []Widget{
									Label{Text: "同步"},
									ComboBox{AssignTo: &a.cmbSyncMode, Model: syncItems, CurrentIndex: 0, MinSize: Size{110, 0}},
									Label{Text: "频率Hz"},
									LineEdit{AssignTo: &a.lnFreq, Text: "60.00", MinSize: Size{64, 0}},
									Label{Text: "传感器"},
									ComboBox{AssignTo: &a.cmbSensor, Model: sensItems, CurrentIndex: 0, MinSize: Size{96, 0}},
									Label{Text: "通道"},
									ComboBox{AssignTo: &a.cmbChan, Model: chanItems, CurrentIndex: 0, MinSize: Size{52, 0}},
									Label{Text: "波形通道"},
									ComboBox{AssignTo: &a.cmbWaveCh, Model: waveChItems, CurrentIndex: 1, MinSize: Size{104, 0},
										ToolTipText: "WCS 第 6 参数：0=X 1=Y(亮度) 2=Z，一次测一路"},
								},
							},
							Composite{
								Layout: HBox{MarginsZero: true, Spacing: 6},
								Children: []Widget{
									Label{Text: "点数"},
									ComboBox{AssignTo: &a.cmbPoints, Model: pointItems, CurrentIndex: 4, MinSize: Size{100, 0}},
									Label{Text: "间隔"},
									ComboBox{AssignTo: &a.cmbInterval, Model: ivlItems, CurrentIndex: 0, MinSize: Size{60, 0}},
									CheckBox{AssignTo: &a.chkAuto, Text: "自动设定"},
									CheckBox{AssignTo: &a.chkZRC, Text: "先零点校准", Checked: true},
									CheckBox{AssignTo: &a.chkSkipSetup, Text: "条件不变跳过设置", Checked: true},
									CheckBox{AssignTo: &a.chkNoWait, Text: "组间不等待"},
									CheckBox{AssignTo: &a.chkOverlay, Text: "叠加保留"},
									HSpacer{},
									PushButton{AssignTo: &a.btnMeasure, Text: "▶ 测量波形", MinSize: Size{110, 0}, OnClicked: a.onMeasure},
									PushButton{AssignTo: &a.btnMeasureXYZ, Text: "▶ 测 XYZ", MinSize: Size{90, 0}, OnClicked: a.onMeasureXYZ,
										ToolTipText: "静态测量：FCS,0,0 + MMS,0 + MES,1，由 CIE-x/CIE-y/亮度换算 X/Y/Z"},
									PushButton{AssignTo: &a.btnStop, Text: "停止", MinSize: Size{64, 0}, Enabled: false, OnClicked: a.onStopMeasure},
									PushButton{AssignTo: &a.btnExport, Text: "导出CSV", MinSize: Size{84, 0}, OnClicked: a.onExport},
									PushButton{AssignTo: &a.btnCopy, Text: "复制数据", MinSize: Size{84, 0}, OnClicked: a.onCopy},
									PushButton{AssignTo: &a.btnSaveBmp, Text: "存图", MinSize: Size{64, 0}, OnClicked: a.onSaveBmp},
								},
							},
							CustomWidget{
								AssignTo:            &a.canvas,
								ClearsBackground:    true,
								InvalidatesOnResize: true,
								PaintPixels:         a.paint,
								StretchFactor:       1,
								MinSize:             Size{400, 260},
							},
							// ---------------- 远程控制条 ----------------
							Composite{
								Layout: HBox{MarginsZero: true, Spacing: 6},
								Children: []Widget{
									Label{Text: "远程监听"},
									LineEdit{AssignTo: &a.lnRemoteAddr, Text: "0.0.0.0:7002", MinSize: Size{130, 0}},
									Label{Text: "保存到"},
									LineEdit{AssignTo: &a.lnRemoteDir, Text: "D:\\ca410", MinSize: Size{150, 0}, StretchFactor: 1},
									PushButton{AssignTo: &a.btnRemoteDir, Text: "…", MinSize: Size{32, 0}, OnClicked: a.onPickDir},
									PushButton{AssignTo: &a.btnRemote, Text: "开启", MinSize: Size{64, 0}, OnClicked: a.onRemoteToggle},
									Label{AssignTo: &a.lblRemote, Text: "未监听", MinSize: Size{90, 0}},
								},
							},
							// ---------------- 本机地址（UIS 填这里）----------------
							Composite{
								Layout: HBox{MarginsZero: true, Spacing: 6},
								Children: []Widget{
									Label{Text: "UIS 填"},
									LineEdit{AssignTo: &a.lnLocalIPs, ReadOnly: true, MinSize: Size{280, 0}, StretchFactor: 1},
									PushButton{AssignTo: &a.btnRefreshIP, Text: "刷新IP", MinSize: Size{70, 0}, OnClicked: a.onRefreshIP},
									PushButton{AssignTo: &a.btnCopyIP, Text: "复制", MinSize: Size{56, 0}, OnClicked: a.onCopyIP},
									Label{Text: "换电脑/换网口后点刷新", MinSize: Size{150, 0}},
								},
							},
							// ---------------- 通信速率 ----------------
							Composite{
								Layout: HBox{MarginsZero: true, Spacing: 6},
								Children: []Widget{
									Label{Text: "通信速率"},
									ComboBox{AssignTo: &a.cmbSpeed, Model: []string{"38400 (默认)", "57600", "115200", "230400"}, CurrentIndex: 0, MinSize: Size{130, 0}},
									PushButton{AssignTo: &a.btnSpeed, Text: "切换", MinSize: Size{64, 0}, OnClicked: a.onSwitchSpeed},
									Label{AssignTo: &a.lblSpeed, Text: "探头断电自动恢复 38400", MinSize: Size{200, 0}},
								},
							},
							Label{AssignTo: &a.status, Text: "就绪。选端口 → 打开串口 → 测量波形。", TextAlignment: AlignNear},
							Label{AssignTo: &a.lblXYZ, Text: "XYZ：—（点「测 XYZ」或由 UIS 发 MEAS --mode xyz）", TextAlignment: AlignNear},
						},
					},
					// 右：日志
					Composite{
						Layout:        VBox{MarginsZero: true},
						StretchFactor: 2,
						Children: []Widget{
							TextEdit{
								AssignTo:      &a.logTE,
								ReadOnly:      true,
								VScroll:       true,
								MinSize:       Size{320, 0},
								Font:          Font{Family: "Consolas", PointSize: 9},
								Text:          "",
								StretchFactor: 1,
							},
						},
					},
				},
			},
		},
	}.Create()
	if err != nil {
		return err
	}

	a.logTE.SetMaxLength(0)
	a.logStop = make(chan struct{})
	go a.logFlusher()
	a.log("[系统] CA-410 串口工具启动")
	a.applyCfgBaud()
	a.refreshIPText()
	a.log("[提示] CA-410 默认 38400 / 7数据位 / 偶校验 / 2停止位")
	a.log("[提示] 若 USB 转串口芯片不支持 RTS/CTS，可能导致长响应丢字符")
	a.log("[提示] 建议先取消「硬件流控」，用 RTS 高 + 足够延时")
	return nil
}

// ============================================================ 日志
func (a *App) log(s string) {
	ts := time.Now().Format("15:04:05.000")
	line := fmt.Sprintf("[%s] %s\r\n", ts, s)
	// 只入队，不等 UI。真正的写入由 logFlusher 定时批量完成。
	a.logMu.Lock()
	a.logBuf.WriteString(line)
	if a.logBuf.Len() > maxLogPending {
		// 积压太多说明 UI 跟不上，丢弃旧内容保新内容
		cur := a.logBuf.String()
		keep := cur[len(cur)-maxLogPending/2:]
		a.logBuf.Reset()
		a.logBuf.WriteString(keep)
	}
	a.logMu.Unlock()
}

const (
	maxLogPending = 200000 // 待写入缓冲上限
	maxLogChars   = 600000 // 控件内字符数上限（只统计长度，绝不重建文本）
)

// logFlusher 每 120ms 把缓冲一次性刷进控件。
// 这样无论日志多密集，UI 线程每秒最多被打扰 8 次，
// 而不是每行一次 —— 这是长时间测量时界面不卡的关键。
func (a *App) logFlusher() {
	tick := time.NewTicker(120 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			a.logMu.Lock()
			if a.logBuf.Len() == 0 {
				a.logMu.Unlock()
				continue
			}
			text := a.logBuf.String()
			a.logBuf.Reset()
			a.logMu.Unlock()

			t := text
			a.mw.Synchronize(func() {
				// 绝不能在 UI 线程上做 SetText 全量重建：
				// 几十万字符的 TextEdit 重建一次要数秒，会把界面锁死（表现为窗口变白、按钮无响应）。
				// 这里只按累计长度判断，超限时整体清空一次，代价可忽略。
				if a.logChars > maxLogChars {
					a.logTE.SetText("")
					a.logChars = 0
				}
				a.logTE.AppendText(t)
				a.logChars += len(t)
			})
		case <-a.logStop:
			return
		}
	}
}

func (a *App) setStatus(s string) {
	a.mw.Synchronize(func() { _ = a.status.SetText(s) })
}

// ============================================================ 串口操作
func (a *App) curParity() (int, string, int, int, bool) {
	baud, _ := strconv.Atoi(a.cmbBaud.Text())
	db, _ := strconv.Atoi(a.cmbData.Text())
	sb, _ := strconv.Atoi(a.cmbStop.Text())
	par := a.cmbParity.Text()
	flow := a.chkFlow.Checked()
	return baud, par, db, sb, flow
}

func (a *App) onRefresh() {
	ports := ListPorts()
	a.cmbPort.SetModel(ports)
	if len(ports) > 0 {
		a.cmbPort.SetCurrentIndex(0)
	}
	a.log(fmt.Sprintf("[端口] 发现 %d 个: %s", len(ports), strings.Join(ports, " ")))
}

func (a *App) onRTS() {
	if a.ser == nil {
		return
	}
	a.ser.SetRTS(a.chkRTS.Checked())
	a.log(fmt.Sprintf("[RTS] %v", a.chkRTS.Checked()))
}

func (a *App) onOpen() {
	if a.ser != nil {
		a.ser.Close()
		a.ser = nil
		a.setupMu.Lock()
		a.setupValid = false
		a.setupMu.Unlock()
		a.btnOpen.SetText("打开串口")
		a.chkRTS.SetEnabled(false)
		a.setStatus("串口已关闭")
		a.log("[串口] 已关闭")
		return
	}
	port := a.cmbPort.Text()
	if port == "" {
		a.log("[错误] 未选择端口")
		return
	}
	baud, par, db, sb, flow := a.curParity()
	s, err := OpenSerial(port, baud, db, par, sb, flow)
	if err != nil {
		a.log("[错误] " + err.Error())
		walk.MsgBox(a.mw, "打开失败", err.Error(), walk.MsgBoxIconError)
		return
	}
	a.ser = s
	// 新打开的串口/探头状态未知，强制下次完整设置
	a.setupMu.Lock()
	a.setupValid = false
	a.setupMu.Unlock()
	a.btnOpen.SetText("关闭串口")
	a.chkRTS.SetEnabled(!flow)
	a.log(fmt.Sprintf("[串口] 已打开 %s  %d/%d/%s/%d  流控=%v", port, baud, db, par, sb, flow))
	a.setStatus("串口已打开: " + port)
}

// 核心：发送并读一行
func (a *App) sendCmd(cmd string, timeout time.Duration) (string, error) {
	if a.ser == nil {
		return "", fmt.Errorf("串口未打开")
	}
	resp, err := a.ser.WriteRead(cmd, timeout)
	if err != nil && resp == "" {
		return "", err
	}
	return resp, err
}

func (a *App) onPreset() {
	i := a.cmbPreset.CurrentIndex()
	if i <= 0 {
		return
	}
	a.lnCmd.SetText(PresetCmds[i-1].Cmd)
}

func (a *App) onCmdKey(key walk.Key) {
	if key == walk.KeyReturn {
		a.onSend()
	}
}

func (a *App) onSend() {
	cmd := strings.TrimSpace(a.lnCmd.Text())
	if cmd == "" {
		return
	}
	go func() {
		resp, err := a.sendCmd(cmd, 20*time.Second)
		if err != nil && resp == "" {
			a.log(fmt.Sprintf("> %s\r\n  ✗ %v", cmd, err))
			return
		}
		a.log(fmt.Sprintf("> %s\r\n< %s", cmd, resp))
		if err != nil {
			a.log("  ⚠ " + err.Error())
		}
	}()
}

func (a *App) onLoop() {
	if a.loopOn {
		a.loopOn = false
		a.btnLoop.SetText("循环")
		return
	}
	cmd := strings.TrimSpace(a.lnCmd.Text())
	if cmd == "" {
		return
	}
	p, err := strconv.Atoi(a.lnPeriod.Text())
	if err != nil || p < 50 {
		p = 1000
	}
	a.loopOn = true
	a.btnLoop.SetText("停止循环")
	go func() {
		for a.loopOn {
			resp, e := a.sendCmd(cmd, 10*time.Second)
			if e != nil && resp == "" {
				a.log(fmt.Sprintf("> %s  ✗ %v", cmd, e))
			} else {
				a.log(fmt.Sprintf("> %s\r\n< %s", cmd, resp))
			}
			time.Sleep(time.Duration(p) * time.Millisecond)
		}
	}()
}

// ============================================================ 波形测量

// measResult 一轮测量的结果快照。
// 每次测量独立生成，按代号发布；远程/界面都只认自己那一轮，
// 避免拿到上一次测量遗留的数据。
type measResult struct {
	Gen    int64
	OK     bool
	Mode   string // "wave" | "xyz"
	WaveCh int    // 波形受光通道 0=X 1=Y 2=Z
	Wave   []float64
	Freq   float64
	Exp    int
	Stat   WaveStat
	XYZ    *XYZResult // Mode=="xyz" 时有效
	Err    string
}

// measOverride 远程请求带来的参数覆盖。字段为 nil/空表示「沿用界面设置」。
// 用指针/负数区分「没传」和「传了 0」，因为传感器 0、通道 0 都是合法值。
type measOverride struct {
	Mode     string // "wave" | "xyz"
	Freq     string
	Sensor   int // -1 = 不改
	WaveCh   int // -1 = 不改
	Chan     int // -1 = 不改
	Exp      int // 0 = 不改
	Interval int // 0 = 不改
	ZRC      int // -1 = 不改，0 = 不做，1 = 做
}

// newMeasOverride 构造一份「什么都不覆盖」的参数。
// 关键：Sensor/WaveCh/Chan/ZRC 的「不改」必须是 -1，不能靠 Go 的零值 0 ——
// 零值 0 会被 doMeasure 当成「显式传了 0」，于是界面选的 Y 通道被改成 X、
// 勾上的「先零点校准」被悄悄关掉。
func newMeasOverride(mode string) *measOverride {
	return &measOverride{Mode: mode, Sensor: -1, WaveCh: -1, Chan: -1, ZRC: -1}
}

func (a *App) onStopMeasure() {
	a.stopFlag = true
	a.log("[测量] 已请求停止")
}

func (a *App) onMeasure() {
	a.startMeasure("wave")
}

// onMeasureXYZ 界面「测 XYZ」按钮：走静态测量，波形图不动。
func (a *App) onMeasureXYZ() {
	a.startMeasure("xyz")
}

// startMeasure 启动一轮测量。mode: "wave" | "xyz"
func (a *App) startMeasure(mode string) {
	if a.ser == nil {
		walk.MsgBox(a.mw, "提示", "请先打开串口", walk.MsgBoxIconWarning)
		return
	}
	if !atomic.CompareAndSwapInt32(&a.busyFlag, 0, 1) {
		return
	}
	gen := a.newMeasGen()
	go a.runMeasure(gen, true, newMeasOverride(mode))
}

// isBusy 原子读取忙碌标志
func (a *App) isBusy() bool { return atomic.LoadInt32(&a.busyFlag) == 1 }

// newMeasGen 分配一个新测量代号
func (a *App) newMeasGen() int64 { return a.hub.Begin() }

// waitGen 阻塞等待某一代号测量结束
func (a *App) waitGen(gen int64, d time.Duration) bool { return a.hub.Wait(gen, d) }

// finishGen 发布本轮结果并唤醒该代号的等待者
func (a *App) finishGen(gen int64, r measResult) { a.hub.Publish(gen, r, r.OK) }

// snapshotFor 取出专属于某一代号的结果；代号不匹配视为失败，绝不回退旧数据
func (a *App) snapshotFor(gen int64) (measResult, bool) {
	return a.hub.Get(gen)
}

// setBusy 更新忙碌标志。
// 测量启动一律走 CAS，同一时刻只可能有一轮在跑，因此结束时直接清零即可，
// 不存在"提前放开"的问题，也不会卡在 pending 判定里。
func (a *App) setBusy(b bool) {
	if b {
		atomic.StoreInt32(&a.busyFlag, 1)
		return
	}
	atomic.StoreInt32(&a.busyFlag, 0)
}

// runMeasure 执行一轮测量并把结果发布到该代号下
func (a *App) runMeasure(gen int64, interactive bool, ov *measOverride) {
	r := measResult{Gen: gen, Err: "measure aborted"}
	defer func() {
		// 兜底：任何 panic 都要发布失败结果并放开忙标志，
		// 否则远程请求会一直等到超时，界面按钮也会永远禁用。
		if p := recover(); p != nil {
			a.log(fmt.Sprintf("[错误] 测量异常中止: %v", p))
			r = measResult{Gen: gen, OK: false, Err: fmt.Sprintf("measure panic: %v", p)}
		}
		a.finishGen(gen, r)
		a.setBusy(false)
		if interactive {
			a.mw.Synchronize(func() {
				a.btnMeasure.SetEnabled(true)
				if a.btnMeasureXYZ != nil {
					a.btnMeasureXYZ.SetEnabled(true)
				}
				a.btnStop.SetEnabled(false)
			})
		}
	}()
	a.stopFlag = false
	if interactive {
		a.mw.Synchronize(func() {
			a.btnMeasure.SetEnabled(false)
			if a.btnMeasureXYZ != nil {
				a.btnMeasureXYZ.SetEnabled(false)
			}
			a.btnStop.SetEnabled(true)
		})
	}

	r = a.doMeasure(ov)
	r.Gen = gen
}

// doMeasure 执行一轮完整测量。
//
// 两种模式：
//   wave —— 波形测量，回答「某一路（X/Y/Z）的值随时间怎么变」；
//   xyz  —— 静态测量，回答「此刻 X/Y/Z 各是多少」，由 CIE-x/CIE-y/亮度换算而来。
//
// ov != nil 时（UIS 远程请求）用请求参数覆盖界面设置；
// 界面按钮走 ov == nil，完全按界面当前选择。
func (a *App) doMeasure(ov *measOverride) (out measResult) {
	out = measResult{Err: "measure failed"}
	fail := func(reason string) {
		out = measResult{OK: false, Err: reason}
	}

	// ---- 参数快照（后台 goroutine 只认这份拷贝）----
	mode := "wave"
	syncIdx := a.cmbSyncMode.CurrentIndex()
	sensorIdx := a.cmbSensor.CurrentIndex()
	chanIdx, _ := strconv.Atoi(a.cmbChan.Text())
	exp := 10
	if i := a.cmbPoints.CurrentIndex(); i >= 0 {
		exp = 6 + i
	}
	ivl, _ := strconv.Atoi(a.cmbInterval.Text())
	if ivl <= 0 {
		ivl = 1
	}
	autoMode := 0
	if a.chkAuto.Checked() {
		autoMode = 1
	}
	freqStr := strings.TrimSpace(a.lnFreq.Text())
	if freqStr == "" {
		freqStr = "60.00"
	}
	// 波形受光通道：0=X 1=Y(亮度) 2=Z。WDR 每点只回一路，要三路就测三遍。
	waveCh := 1
	if a.cmbWaveCh != nil {
		waveCh = a.cmbWaveCh.CurrentIndex()
	}
	doZRC := a.chkZRC.Checked()

	if ov != nil {
		if ov.Mode != "" {
			mode = ov.Mode
		}
		if strings.TrimSpace(ov.Freq) != "" {
			freqStr = strings.TrimSpace(ov.Freq)
		}
		if ov.Sensor >= 0 {
			sensorIdx = ov.Sensor
		}
		if ov.WaveCh >= 0 {
			waveCh = ov.WaveCh
		}
		if ov.Chan >= 0 {
			chanIdx = ov.Chan
		}
		if ov.Exp >= 6 && ov.Exp <= 15 {
			exp = ov.Exp
		}
		if ov.Interval > 0 {
			ivl = ov.Interval
		}
		if ov.ZRC >= 0 {
			doZRC = ov.ZRC == 1
		}
	}
	if sensorIdx < 0 || sensorIdx > 1 {
		sensorIdx = 0
	}
	if waveCh < 0 || waveCh > 2 {
		waveCh = 1
	}
	out.Mode = mode
	out.WaveCh = waveCh

	step := func(desc, cmd string, to time.Duration) (string, bool) {
		if a.stopFlag {
			return "", false
		}
		a.setStatus(desc)
		resp, err := a.sendCmd(cmd, to)
		if err != nil && resp == "" {
			a.log(fmt.Sprintf("> %s\r\n  ✗ %v (%s)", cmd, err, desc))
			return "", false
		}
		a.log(fmt.Sprintf("> %s\r\n< %s", cmd, resp))
		// 只认 OK00 为成功。以前用 "OK" 前缀判断，把 OK04（亮度超出可测范围、
		// 数据是 -99999999 占位）也当成成功，于是"测量成功"却没有任何有效数据，
		// 探头内部仍残留上一轮结果 —— 正是读到旧数据的另一个来源。
		if code := firstField(resp); !IsOK(code) {
			a.log(fmt.Sprintf("  ✗ %s 失败: %s", desc, resp))
			return resp, false
		}
		return resp, true
	}

	// ---- 设置命令 ----
	scsCmd := "SCS,3"
	switch syncIdx {
	case 0:
		scsCmd = "SCS,4," + freqStr
	case 1:
		scsCmd = "SCS,3"
	case 2:
		scsCmd = "SCS,0"
	case 3:
		scsCmd = "SCS,1"
	case 4:
		scsCmd = "SCS,2"
	case 5:
		scsCmd = "SCS,5," + freqStr
	}
	mchCmd := fmt.Sprintf("MCH,%d", chanIdx)

	// ================================================ 静态 XYZ
	if mode == "xyz" {
		// FCS,0,0 = FMA 测量 + XYZ 传感器；MMS,0 = 同时测量（色彩+闪烁）。
		// 这两条也是「测完波形测不了亮度」的解药：波形模式会停在 FCS,2 + MMS,2，
		// 不掰回来的话 MES,1 回的是闪烁数据，没有 CIE-x/CIE-y/亮度 三段。
		fcsCmd := "FCS,0,0"
		mmsCmd := "MMS,0"

		a.setupMu.Lock()
		sameSetup := a.chkSkipSetup.Checked() && a.setupValid &&
			a.setupMode == "xyz" &&
			a.setupScs == scsCmd && a.setupFcs == fcsCmd &&
			a.setupMms == mmsCmd && a.setupMch == mchCmd
		a.setupValid = false
		a.setupMu.Unlock()

		if !sameSetup {
			if _, ok := step("1/7 建立通信", "COM,1", 5*time.Second); !ok {
				fail("COM,1 建立通信失败")
				return
			}
			time.Sleep(30 * time.Millisecond)
			if _, ok := step("2/7 设置同步", scsCmd, 5*time.Second); !ok {
				fail("SCS 设置同步失败：" + scsCmd)
				return
			}
			time.Sleep(30 * time.Millisecond)
			if _, ok := step("3/7 切回 FMA 模式", fcsCmd, 5*time.Second); !ok {
				fail("FCS 模式切换失败：" + fcsCmd)
				return
			}
			time.Sleep(30 * time.Millisecond)
			if _, ok := step("4/7 同时测量", mmsCmd, 5*time.Second); !ok {
				fail("MMS 失败：" + mmsCmd)
				return
			}
			time.Sleep(30 * time.Millisecond)
			if _, ok := step("5/7 校准通道", mchCmd, 5*time.Second); !ok {
				fail("MCH 校准通道失败：" + mchCmd)
				return
			}
			time.Sleep(30 * time.Millisecond)
			a.setupMu.Lock()
			a.setupMode = "xyz"
			a.setupScs, a.setupFcs, a.setupMms = scsCmd, fcsCmd, mmsCmd
			a.setupWcs, a.setupMch = "", mchCmd
			a.setupValid = true
			a.setupMu.Unlock()
		} else {
			a.log("[设置] 条件未变，跳过设置，仅重新进入远程模式")
			if _, ok := step("1/2 进入远程", "COM,1", 5*time.Second); !ok {
				fail("COM,1 进入远程失败")
				return
			}
			time.Sleep(30 * time.Millisecond)
			a.setupMu.Lock()
			a.setupValid = true
			a.setupMu.Unlock()
		}

		if doZRC {
			if _, ok := step("6/7 零点校准", "ZRC", 30*time.Second); !ok {
				fail("ZRC 零点校准失败")
				return
			}
			time.Sleep(100 * time.Millisecond)
		}

		respMES, errMES := a.sendCmd("MES,1", 180*time.Second)
		a.setStatus("7/7 执行测量")
		a.log(fmt.Sprintf("> MES,1\r\n< %s", respMES))
		if errMES != nil && respMES == "" {
			a.log(fmt.Sprintf("  ✗ MES,1 失败: %v", errMES))
			fail("MES,1 无响应")
			return
		}
		mesCode := firstField(respMES)
		if !IsAccepted(mesCode) {
			a.log(fmt.Sprintf("  ✗ 7/7 执行测量 失败: %s", respMES))
			fail("MES,1 测量失败：" + mesCode)
			return
		}
		// 收尾：退出远程模式，避免下一次 COM,1 被判 ER10
		a.sendCmd("COM,0", 5*time.Second)

		pcode, probe, cx, cy, clv, okp := ParseCIE(respMES)
		if !okp {
			a.log("[错误] 应答里取不到 CIE-x/CIE-y/亮度：" + respMES)
			fail("MES,1 应答无法解析（缺 CIE-x/CIE-y/亮度 三段）")
			return
		}
		res := XYZResult{Code: pcode, Probe: probe, Lv: clv, CIE_x: cx, CIE_y: cy, Raw: respMES}
		if res.Invalid() {
			if IsBelowRange(pcode) || IsBelowRange(mesCode) {
				a.log("[错误] 亮度低于可测范围（OK04），无法换算 XYZ")
				fail("亮度低于可测范围（OK04），无法换算 XYZ，请提高亮度或换更高量程")
			} else {
				a.log("[错误] 测得无效占位值 -99999999，亮度低于可测范围")
				fail("测得无效值（-99999999），亮度低于可测范围")
			}
			return
		}
		X, Y, Z, okc := DeriveXYZ(cx, cy, clv)
		if !okc {
			a.log(fmt.Sprintf("[错误] 色度坐标异常，无法换算 XYZ：x=%.6f y=%.6f Lv=%.6f", cx, cy, clv))
			fail(fmt.Sprintf("色度坐标异常（x=%.6f y=%.6f），无法换算 XYZ", cx, cy))
			return
		}
		res.X, res.Y, res.Z = X, Y, Z

		txt := fmt.Sprintf("X %.6f   Y %.6f   Z %.6f\r\nx %.6f   y %.6f   亮度 %.6f",
			X, Y, Z, cx, cy, clv)
		a.mw.Synchronize(func() {
			a.lastXYZ = res
			a.lastMode = "xyz"
			if a.lblXYZ != nil {
				_ = a.lblXYZ.SetText(fmt.Sprintf("X %.4f  Y %.4f  Z %.4f | x %.4f y %.4f 亮度 %.3f",
					X, Y, Z, cx, cy, clv))
			}
		})
		a.log("[结果] " + txt)
		a.setStatus(fmt.Sprintf("XYZ 测量完成：X=%.4f Y=%.4f Z=%.4f", X, Y, Z))
		return measResult{OK: true, Mode: "xyz", WaveCh: waveCh, XYZ: &res}
	}

	// ================================================ 波形
	fcsCmd := fmt.Sprintf("FCS,2,%d", sensorIdx)
	mmsCmd := "MMS,2"
	// 语法：WCS,<固定0>,<自动设定>,<点数指数>,<组间隔>,<受光通道>
	// 第 5 个参数才是受光通道（0=X 1=Y 2=Z）。以前把 FCS 的传感器值塞到第 1 位、
	// 通道写死 1，靠默认值恰好拼成 0,0,10,1,1 才一直没暴露。
	wcsCmd := fmt.Sprintf("WCS,0,%d,%d,%d,%d", autoMode, exp, ivl, waveCh)

	// 条件没变则跳过整套设置，只发 MES
	a.setupMu.Lock()
	sameSetup := a.chkSkipSetup.Checked() && a.setupValid &&
		a.setupMode == "wave" &&
		a.setupScs == scsCmd && a.setupFcs == fcsCmd &&
		a.setupMms == mmsCmd && a.setupWcs == wcsCmd &&
		a.setupMch == mchCmd
	a.setupMu.Unlock()
	// 任何一次测量前都让缓存失效，只有成功发出才重新置为有效
	a.setupMu.Lock()
	a.setupValid = false
	a.setupMu.Unlock()

	if sameSetup {
		a.log("[设置] 测量条件未变，跳过 SCS/FCS/MMS/WCS/MCH，仅重新进入远程模式后测量")
		// 上次测量结束时发过 COM,0 退出了远程模式，必须重新进入，
		// 否则 MES,1 会被拒绝（ER10）。但探头内部的测量条件仍然保留，
		// 所以只需 COM,1，不必重发那 5 条设置命令。
		if _, ok := step("1/2 进入远程", "COM,1", 5*time.Second); !ok {
			fail("COM,1 进入远程失败")
			return
		}
		time.Sleep(30 * time.Millisecond)
		a.setupMu.Lock()
		a.setupValid = true
		a.setupMu.Unlock()
	}

	if !sameSetup {
		// 1. COM,1
		if _, ok := step("1/9 建立通信", "COM,1", 5*time.Second); !ok {
			fail("COM,1 建立通信失败")
			return
		}
		time.Sleep(30 * time.Millisecond)
		// 2. SCS
		if _, ok := step("2/9 设置同步", scsCmd, 5*time.Second); !ok {
			fail("SCS 设置同步失败：" + scsCmd)
			return
		}
		time.Sleep(30 * time.Millisecond)
		// 3. FCS 波形 + 传感器
		if _, ok := step("3/9 波形测量模式", fcsCmd, 5*time.Second); !ok {
			fail("FCS 波形模式失败：" + fcsCmd)
			return
		}
		time.Sleep(30 * time.Millisecond)
		// 4. MMS 仅闪烁测量
		if _, ok := step("4/9 仅闪烁测量", mmsCmd, 5*time.Second); !ok {
			fail("MMS 失败：" + mmsCmd)
			return
		}
		time.Sleep(30 * time.Millisecond)
		// 5. WCS
		if _, ok := step("5/9 波形条件", wcsCmd, 8*time.Second); !ok {
			fail("WCS 波形条件失败：" + wcsCmd)
			return
		}
		time.Sleep(30 * time.Millisecond)
		// 6. 校准通道
		if _, ok := step("6/9 校准通道", mchCmd, 5*time.Second); !ok {
			fail("MCH 校准通道失败：" + mchCmd)
			return
		}
		time.Sleep(30 * time.Millisecond)
		// 设置成功后记下，供下次比对
		a.setupMu.Lock()
		a.setupMode = "wave"
		a.setupScs, a.setupFcs, a.setupMms = scsCmd, fcsCmd, mmsCmd
		a.setupWcs, a.setupMch = wcsCmd, mchCmd
		a.setupValid = true
		a.setupMu.Unlock()
	}

	// 7. ZRC（可选）
	if doZRC {
		if _, ok := step("7/9 零点校准", "ZRC", 30*time.Second); !ok {
			fail("ZRC 零点校准失败")
			return
		}
	}

	// 8. MES
	// 注意：MES,1 回 OK04 表示"测量确实执行了，但亮度低于可测范围"。
	// 这不是通信失败 —— 波形流程必须照常走完（否则低亮度场景直接测不了），
	// 真正的无效数据由后面取数阶段的占位值校验来拦。只有 ER 类错误才中止。
	respMES, errMES := a.sendCmd("MES,1", 180*time.Second)
	a.setStatus("8/9 执行测量")
	a.log(fmt.Sprintf("> MES,1\r\n< %s", respMES))
	if errMES != nil && respMES == "" {
		a.log(fmt.Sprintf("  ✗ MES,1 失败: %v", errMES))
		fail("MES,1 无响应")
		return
	}
	mesCode := firstField(respMES)
	if !IsAccepted(mesCode) {
		a.log(fmt.Sprintf("  ✗ 8/9 执行测量 失败: %s", respMES))
		fail("MES,1 测量失败：" + mesCode)
		return
	}
	belowRange := IsBelowRange(mesCode)
	if belowRange {
		a.log("[提示] 测量完成但亮度低于可测范围（OK04），波形数据可能无效")
	}

	// 9. WDR,0
	resp0, ok := step("9/9 读取组数", "WDR,0", 20*time.Second)
	if !ok {
		fail("WDR,0 读取组数失败")
		return
	}
	probe, sets, freq, sexp, err := ParseWDR0(resp0)
	if err != nil {
		a.log("[错误] " + err.Error())
		fail("WDR,0 解析失败")
		return
	}
	if sets <= 0 || sexp <= 0 || sexp > 20 {
		a.log(fmt.Sprintf("[错误] 探头返回参数异常：组数=%d 指数=%d", sets, sexp))
		fail("探头返回参数异常")
		return
	}
	total := 1 << sexp
	perSet := total / sets
	a.log(fmt.Sprintf("[信息] 探头=%s 组数=%d 采样频率=%.10fHz 指数=%d(共%d点) 每组=%d点",
		probe, sets, freq, sexp, total, perSet))

	// 10. WDR,1..sets
	var wave []float64
	bad := 0
	interrupted := false
	noWait := a.chkNoWait.Checked()
	retries := 0
	parseBad := 0
	lastStatus := time.Now()
	for i := 1; i <= sets; i++ {
		if a.stopFlag {
			a.log("[测量] 已中断")
			fail("测量已被停止")
			interrupted = true
			break
		}
		// 进度条式状态更新必须限流：setStatus 会阻塞等待 UI 线程，
		// 每组都调一次会在组数多时把测量拖慢、甚至让界面假死。
		if time.Since(lastStatus) > 250*time.Millisecond || i == sets {
			a.setStatus(fmt.Sprintf("取数 %d/%d", i, sets))
			lastStatus = time.Now()
		}
		cmd := fmt.Sprintf("WDR,%d", i)
		r, e := a.sendCmd(cmd, 30*time.Second)

		// 不等待模式下若返回空，多半是设备还没准备好，重试一次兜底
		if (e != nil || r == "") && noWait {
			retries++
			time.Sleep(20 * time.Millisecond)
			r, e = a.sendCmd(cmd, 30*time.Second)
		}
		if e != nil && r == "" {
			// 只记录失败，不记录成功读取（成功是常态，逐组写日志会拖垮界面）
			msg := fmt.Sprintf("WDR,%d ✗ %v", i, e)
			// 顺带报告串口驱动错误标志，用于区分"设备没回"还是"串口出错"
			if a.ser != nil {
				if ef := a.ser.LastErrFlags(); ef != 0 {
					msg += "  串口错误:" + CommErrText(ef)
				}
			}
			a.log(msg)
			bad++
			continue
		}
		// 静默处理：WDR,1..N 的内容不写日志
		vals, perr := ParseWaveSet(r, perSet)
		if perr != nil {
			// 解析异常才记一笔，便于排查
			parseBad++
			bad++
		}
		wave = append(wave, vals...)
		if !noWait {
			time.Sleep(10 * time.Millisecond)
		}
	}
	// 汇总一行，替代逐组日志
	a.log(fmt.Sprintf("[取数] 完成 %d/%d 组，异常 %d 组，重试 %d 次",
		sets-bad, sets, bad, retries))

	// 收尾
	a.sendCmd("COM,0", 5*time.Second)

	if len(wave) == 0 {
		a.log("[错误] 没有取到任何波形数据")
		if interrupted {
			fail("测量已被停止")
			return
		}
		fail("没有取到任何波形数据")
		return
	}
	if len(wave) != total {
		// 不阻断，但必须显式告警：这仍属本轮数据，只是有几组没取到
		a.log(fmt.Sprintf("[警告] 本轮波形点数不完整：%d/%d（%d 组异常）", len(wave), total, bad))
	}

	// 无效占位值校验：探头在测不到有效值时用 -99999999 填充。
	// 这些不是"某一次测试的结果"，把整段占位值写成 CSV 毫无意义，必须拦下来。
	if nInv := CountInvalid(wave); nInv > 0 {
		if nInv == len(wave) {
			msg := fmt.Sprintf("全部 %d 点均为无效值（-99999999），亮度低于可测范围", len(wave))
			if belowRange {
				msg += "，请提高亮度或改用更高量程的探头"
			}
			a.log("[错误] " + msg)
			fail(msg)
			return
		}
		a.log(fmt.Sprintf("[警告] %d/%d 点为无效值（低于可测范围），结果仅供参考", nInv, len(wave)))
	}

	// 统计
	st := Analyze(wave, freq, sexp)
	a.mw.Synchronize(func() {
		a.wave = wave
		a.freq = freq
		a.exp = sexp
		a.lastStat = st
		a.lastMode = "wave"
		a.statText = "" // 防止绘图时沿用上一轮标题
		a.canvas.Invalidate()
	})

	statStr := fmt.Sprintf(
		"通道 %s | 点数 %d | 频率 %.10f Hz | 总时长 %.3f ms | 每点 %.6f ms\n"+
			"Min %.5f  Max %.5f  Mean %.5f  P-P %.5f\n"+
			"RMS %.5f  闪烁率 %.3f %%",
		waveChName(waveCh), st.N, freq, st.TotalMs, st.DtMs, st.Min, st.Max, st.Mean, st.PP, st.RMS, st.Flicker)
	a.mw.Synchronize(func() { a.statText = statStr })
	a.log("[结果]\n" + statStr)
	if bad > 0 {
		a.log(fmt.Sprintf("[警告] %d 组点数异常", bad))
	}
	a.setStatus(fmt.Sprintf("测量完成：%d 点，P-P=%.5f", st.N, st.PP))
	a.mw.Synchronize(func() { a.canvas.Invalidate() })

	return measResult{OK: true, Mode: "wave", WaveCh: waveCh, Wave: wave, Freq: freq, Exp: sexp, Stat: st}
}

// waveChName 受光通道的中文名
func waveChName(ch int) string {
	switch ch {
	case 0:
		return "X"
	case 2:
		return "Z"
	}
	return "Y(亮度)"
}

// ============================================================ 绘图
func (a *App) paint(canvas *walk.Canvas, update walk.Rectangle) error {
	b := a.canvas.ClientBoundsPixels()
	w, h := b.Width, b.Height
	if w < 40 || h < 40 {
		return nil
	}

	bg, err := walk.NewSolidColorBrush(walk.RGB(250, 250, 250))
	if err != nil {
		return err
	}
	defer bg.Dispose()
	if err := canvas.FillRectanglePixels(bg, b); err != nil {
		return err
	}

	if len(a.wave) == 0 {
		f, _ := walk.NewFont("Segoe UI", 11, 0)
		if f != nil {
			defer f.Dispose()
			_ = canvas.DrawTextPixels("尚未采集波形", f, walk.RGB(150, 150, 150), b, walk.TextCenter|walk.TextVCenter|walk.TextSingleLine)
		}
		return nil
	}

	const ml, mr, mt, mb = 70, 20, 20, 40
	pw, ph := w-ml-mr, h-mt-mb
	if pw <= 10 || ph <= 10 {
		return nil
	}

	min, max := a.wave[0], a.wave[0]
	for _, v := range a.wave {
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

	font, _ := walk.NewFont("Segoe UI", 8, 0)
	if font != nil {
		defer font.Dispose()
	}

	// Y 轴网格 + 刻度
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

	// X 轴网格 + 时间刻度（ms）
	const xDiv = 6
	totalMs := 0.0
	if a.freq > 0 {
		totalMs = 1000.0 / a.freq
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

	// 曲线
	pts := make([]walk.Point, 0, len(a.wave))
	n := len(a.wave)
	for i, v := range a.wave {
		var x int
		if n <= 1 {
			x = ml + pw/2
		} else {
			x = ml + pw*i/(n-1)
		}
		y := mt + ph - int(float64(ph)*(v-min)/span)
		pts = append(pts, walk.Point{X: x, Y: y})
	}
	if curvePen != nil {
		_ = canvas.DrawPolylinePixels(curvePen, pts)
	}

	// 坐标轴
	if axisPen != nil {
		_ = canvas.DrawLinePixels(axisPen, walk.Point{X: ml, Y: mt}, walk.Point{X: ml, Y: mt + ph})
		_ = canvas.DrawLinePixels(axisPen, walk.Point{X: ml, Y: mt + ph}, walk.Point{X: ml + pw, Y: mt + ph})
	}

	// 标题
	if a.statText == "" {
		a.statText = fmt.Sprintf("点数 %d | 频率 %.6f Hz", len(a.wave), a.freq)
	}
	_ = canvas.DrawTextPixels(a.statText, font, walk.RGB(40, 44, 52),
		walk.Rectangle{X: ml, Y: 2, Width: pw, Height: mt + 30}, walk.TextLeft|walk.TextTop)
	return nil
}

// ============================================================ 导出
func (a *App) onExport() {
	// 最近一轮若是静态 XYZ，导出的是那份结果（key,value 两列），不是波形
	if a.lastMode == "xyz" {
		dlg := walk.FileDialog{
			Title:  "保存 XYZ CSV",
			Filter: "CSV 文件 (*.csv)|*.csv|所有文件 (*.*)|*.*",
		}
		ok, err := dlg.ShowSave(a.mw)
		if err != nil || !ok {
			return
		}
		path := dlg.FilePath
		if !strings.HasSuffix(strings.ToLower(path), ".csv") {
			path += ".csv"
		}
		if err := os.WriteFile(path, []byte(ToCSVXYZ(a.lastXYZ)), 0644); err != nil {
			a.log("[导出] 失败: " + err.Error())
			walk.MsgBox(a.mw, "保存失败", err.Error(), walk.MsgBoxIconError)
			return
		}
		a.log("[导出] 已保存 XYZ 结果 " + path)
		return
	}
	if len(a.wave) == 0 {
		a.log("[导出] 无数据")
		return
	}
	dlg := walk.FileDialog{
		Title:  "保存波形 CSV",
		Filter: "CSV 文件 (*.csv)|*.csv|所有文件 (*.*)|*.*",
	}
	ok, err := dlg.ShowSave(a.mw)
	if err != nil || !ok {
		return
	}
	path := dlg.FilePath
	if !strings.HasSuffix(strings.ToLower(path), ".csv") {
		path += ".csv"
	}
	dt := a.lastStat.DtMs
	content := ToCSV(a.wave, dt)
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		a.log("[导出] 失败: " + err.Error())
		walk.MsgBox(a.mw, "保存失败", err.Error(), walk.MsgBoxIconError)
		return
	}
	a.log("[导出] 已保存 " + path)
}

func (a *App) onCopy() {
	if a.lastMode == "xyz" {
		r := a.lastXYZ
		s := fmt.Sprintf("X=%.6f\r\nY=%.6f\r\nZ=%.6f\r\nx=%.6f\r\ny=%.6f\r\nLv=%.6f\r\n",
			r.X, r.Y, r.Z, r.CIE_x, r.CIE_y, r.Lv)
		if err := walk.Clipboard().SetText(s); err != nil {
			a.log("[复制] 失败: " + err.Error())
			return
		}
		a.log("[复制] 已复制 XYZ 结果到剪贴板")
		return
	}
	if len(a.wave) == 0 {
		return
	}
	var sb strings.Builder
	for _, v := range a.wave {
		sb.WriteString(strconv.FormatFloat(v, 'f', 7, 64))
		sb.WriteString("\r\n")
	}
	if err := walk.Clipboard().SetText(sb.String()); err != nil {
		a.log("[复制] 失败: " + err.Error())
		return
	}
	a.log(fmt.Sprintf("[复制] 已复制 %d 个数值到剪贴板", len(a.wave)))
}

func (a *App) onSaveBmp() {
	b := a.canvas.ClientBoundsPixels()
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	bmp, err := walk.NewBitmapForDPI(walk.Size{Width: b.Width, Height: b.Height}, 96)
	if err != nil {
		a.log("[存图] 创建位图失败: " + err.Error())
		return
	}
	defer bmp.Dispose()
	cc, err := walk.NewCanvasFromImage(bmp)
	if err != nil {
		a.log("[存图] 获取画布失败: " + err.Error())
		return
	}
	if err := a.paint(cc, b); err != nil {
		cc.Dispose()
		a.log("[存图] 绘制失败: " + err.Error())
		return
	}
	cc.Dispose()

	dlg := walk.FileDialog{
		Title:  "保存波形图片",
		Filter: "PNG 图片 (*.png)|*.png|所有文件 (*.*)|*.*",
	}
	ok, err := dlg.ShowSave(a.mw)
	if err != nil || !ok {
		return
	}
	path := dlg.FilePath
	if !strings.HasSuffix(strings.ToLower(path), ".png") {
		path += ".png"
	}
	img, err := bmp.ToImage()
	if err != nil {
		a.log("[存图] 取位图数据失败: " + err.Error())
		return
	}
	fh, err := os.Create(path)
	if err != nil {
		a.log("[存图] 创建文件失败: " + err.Error())
		return
	}
	if err := png.Encode(fh, img); err != nil {
		fh.Close()
		a.log("[存图] 编码失败: " + err.Error())
		return
	}
	fh.Close()
	a.log("[存图] 已保存 " + path)
}

var _ = math.Abs
