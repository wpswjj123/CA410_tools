package main

// Gamma 灰阶扫描采集工具 —— 原生 Win32 版
// 对应原 gamma_test_final.py：串口控制 CA-410，全屏铺纯色，逐级扫灰度，导出 Excel。

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"

	"gammatool/internal/core"
)

var user32 = windows.NewLazySystemDLL("user32.dll")

const (
	appTitle   = "Gamma 灰阶扫描采集工具  v2.3"
	baudRate   = 38400
	scsCommand = "SCS,4,60.00"
)

// ============================================================ 参数
type Params struct {
	StartR, StartG, StartB int
	StepR, StepG, StepB    int
	MaxGray                int
	APL                    float64
	// SettleMs 切换灰阶到触发采集之间的等待时间（毫秒）。
	// 屏幕换色后液晶响应和探头积分都需要时间，太快测到的是上一帧，
	// 太慢则整套扫描耗时成倍增加，所以交给用户按屏体调。
	SettleMs  int
	SavePath               string
	ExcelName              string
	Port                   string
}

func (p *Params) points() int {
	return core.Points(p.StartR, p.StartG, p.StartB, p.StepR, p.StepG, p.StepB, p.MaxGray)
}

func maxInt(v ...int) int { return core.MaxInt(v...) }

func clamp255(v int) int { return core.Clamp255(v) }

// ============================================================ 主程序
type App struct {
	mw *walk.MainWindow

	lnStartR, lnStartG, lnStartB *walk.LineEdit
	lnStepR, lnStepG, lnStepB    *walk.LineEdit
	lnMaxGray                    *walk.LineEdit
	lnAPL                        *walk.LineEdit
	lnSettle                     *walk.LineEdit
	lnPath                       *walk.LineEdit
	btnBrowse                    *walk.PushButton
	lnName                       *walk.LineEdit
	cmbPort                      *walk.ComboBox
	btnRefresh                   *walk.PushButton

	btnStart  *walk.PushButton
	btnStop   *walk.PushButton
	pb        *walk.ProgressBar
	lblStatus *walk.Label
	teLog     *walk.TextEdit

	ser      *Serial
	running  atomic.Bool
	stopFlag atomic.Bool

	// 两页共用的串口句柄
	serMu     sync.Mutex
	serPort   string
	serCfg    LineCfg
	bright    *Bright

	// 由 UI 线程持有
	rows      []scanRow
	scanStart time.Time
	params    Params
}

// ============================================================ 共享串口

// getSerial 取得指定端口/参数的串口句柄；已打开且参数一致则复用。
func (a *App) getSerial(port string, cfg LineCfg) (*Serial, error) {
	a.serMu.Lock()
	defer a.serMu.Unlock()
	if a.ser != nil {
		if a.serPort == port && a.serCfg == cfg {
			return a.ser, nil
		}
		a.ser.Close()
		a.ser = nil
	}
	s, err := OpenSerial(port, cfg)
	if err != nil {
		return nil, err
	}
	a.ser, a.serPort, a.serCfg = s, port, cfg
	return s, nil
}

func (a *App) currentSerial() *Serial {
	a.serMu.Lock()
	defer a.serMu.Unlock()
	return a.ser
}

func (a *App) serOpen() bool { return a.currentSerial() != nil }

func (a *App) closeSerial() {
	a.serMu.Lock()
	defer a.serMu.Unlock()
	if a.ser != nil {
		a.ser.Close()
		a.ser = nil
		a.serPort = ""
	}
}

type scanRow struct {
	R, G, B int
	HasData bool
	X, Y    float64
	Lum     float64
	IsErr   bool
}

func main() {
	runtime.LockOSThread()
	a := &App{}
	if err := a.build(); err != nil {
		walk.MsgBox(nil, "启动失败", err.Error(), walk.MsgBoxIconError)
		return
	}
	a.mw.Run()
}

func (a *App) build() error {
	ports := ListPorts()
	if len(ports) == 0 {
		ports = []string{"COM3"}
	}
	a.bright = &Bright{}

	err := MainWindow{
		AssignTo: &a.mw,
		Title:    appTitle,
		Size:     Size{900, 780},
		MinSize:  Size{820, 700},
		Layout:   VBox{Margins: Margins{Left: 12, Top: 12, Right: 12, Bottom: 12}, Spacing: 8},
		Children: []Widget{
			TabWidget{
				Pages: []TabPage{
					{
						Title:  "灰阶扫描",
						Layout: VBox{Margins: Margins{Left: 8, Top: 8, Right: 8, Bottom: 8}, Spacing: 8},
						Children: []Widget{
							GroupBox{
								Title:  "扫描参数（留空或非法值使用默认）",
								Layout: Grid{Columns: 6, Spacing: 6},
								Children: []Widget{
									Label{Text: "起始灰 R"}, LineEdit{AssignTo: &a.lnStartR, Text: "0"},
									Label{Text: "起始灰 G"}, LineEdit{AssignTo: &a.lnStartG, Text: "0"},
									Label{Text: "起始灰 B"}, LineEdit{AssignTo: &a.lnStartB, Text: "0"},

									Label{Text: "步长 R"}, LineEdit{AssignTo: &a.lnStepR, Text: "10"},
									Label{Text: "步长 G"}, LineEdit{AssignTo: &a.lnStepG, Text: "10"},
									Label{Text: "步长 B"}, LineEdit{AssignTo: &a.lnStepB, Text: "10"},

									Label{Text: "最大灰度"}, LineEdit{AssignTo: &a.lnMaxGray, Text: "255"},
									Label{Text: "APL"}, LineEdit{AssignTo: &a.lnAPL, Text: "1"},
									Label{Text: "切换等待ms"}, LineEdit{AssignTo: &a.lnSettle, Text: "300", ToolTipText: "切到新灰阶后等待多久再触发采集（毫秒）"},

									Label{Text: "串口"},
									Composite{
										Layout:     HBox{MarginsZero: true, Spacing: 4},
										ColumnSpan: 5,
										Children: []Widget{
											ComboBox{AssignTo: &a.cmbPort, Model: ports, CurrentIndex: 0, MinSize: Size{90, 0}},
											PushButton{AssignTo: &a.btnRefresh, Text: "刷新", MinSize: Size{56, 0}, OnClicked: a.onRefreshPorts},
										},
									},

									Label{Text: "保存目录"},
									Composite{
										Layout:     HBox{MarginsZero: true, Spacing: 4},
										ColumnSpan: 5,
										Children: []Widget{
											LineEdit{AssignTo: &a.lnPath, Text: defaultSavePath()},
											PushButton{AssignTo: &a.btnBrowse, Text: "浏览…", MinSize: Size{64, 0}, OnClicked: a.onBrowse},
										},
									},

									Label{Text: "文件名"},
									LineEdit{AssignTo: &a.lnName, Text: "W-120hz-normal", ColumnSpan: 5},
								},
							},

							Composite{
								Layout: HBox{MarginsZero: true, Spacing: 8},
								Children: []Widget{
									PushButton{AssignTo: &a.btnStart, Text: "开始扫描", MinSize: Size{110, 34}, OnClicked: a.onStart},
									PushButton{AssignTo: &a.btnStop, Text: "停止", MinSize: Size{80, 34}, Enabled: false, OnClicked: a.onStop},
									ProgressBar{AssignTo: &a.pb, MaxValue: 100},
									Label{AssignTo: &a.lblStatus, Text: "就绪", MinSize: Size{180, 0}},
								},
							},

							TextEdit{AssignTo: &a.teLog, ReadOnly: true, VScroll: true, MinSize: Size{0, 320}},
						},
					},
					a.bright.page(a),
				},
			},
		},
	}.Create()
	if err != nil {
		return err
	}

	// 关窗口时释放共用串口，避免端口被占着下次打不开
	a.mw.Closing().Attach(func(canceled *bool, reason walk.CloseReason) {
		a.closeSerial()
	})
	return nil
}

func defaultSavePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	p := filepath.Join(home, "Documents", "GammaData")
	return p
}

// ui 把 f 投递到 UI 线程执行（主窗口不在了就直接执行）
func (a *App) ui(f func()) {
	if a.mw == nil {
		f()
		return
	}
	a.mw.Synchronize(f)
}

// uiSync 把 f 投递到 UI 线程并【阻塞等待其执行完成】。
// 扫描流程里铺色必须先真正刷到屏幕上再触发测量，
// 否则测到的是上一个灰阶的画面，整组 gamma 数据全错。
func (a *App) uiSync(f func(), timeout time.Duration) bool {
	if a.mw == nil {
		f()
		return true
	}
	done := make(chan struct{})
	a.mw.Synchronize(func() {
		f()
		close(done)
	})
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (a *App) logf(format string, args ...interface{}) {
	msg := fmt.Sprintf(format, args...)
	a.ui(func() {
		a.teLog.AppendText(msg + "\r\n")
	})
}

func (a *App) setStatus(s string) {
	a.ui(func() {
		a.lblStatus.SetText(s)
	})
}

func (a *App) setProgress(cur, total int) {
	a.ui(func() {
		a.pb.SetRange(0, total)
		a.pb.SetValue(cur)
	})
}

func (a *App) onRefreshPorts() {
	ports := ListPorts()
	a.ui(func() {
		a.cmbPort.SetModel(ports)
		if len(ports) > 0 {
			a.cmbPort.SetCurrentIndex(0)
		}
	})
	a.logf("已刷新串口：%v", ports)
}

func (a *App) onBrowse() {
	dir := pickFolder(a.mw, "选择数据保存目录")
	if dir != "" {
		a.lnPath.SetText(dir)
	}
}

// pickFolder 用 SHBrowseForFolder 选目录（walk 未封装这个对话框）
func pickFolder(owner walk.Form, title string) string {
	bi := &win.BROWSEINFO{
		UlFlags:   0x00000001 | 0x00000010, // BIF_RETURNONLYFSDIRS | BIF_NEWDIALOGSTYLE
		LpszTitle: syscall.StringToUTF16Ptr(title),
	}
	if owner != nil {
		bi.HwndOwner = owner.Handle()
	}
	pidl := win.SHBrowseForFolder(bi)
	if pidl == 0 {
		return ""
	}
	defer win.CoTaskMemFree(pidl)
	buf := make([]uint16, win.MAX_PATH)
	if !win.SHGetPathFromIDList(pidl, &buf[0]) {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func atoiOr(s string, def int) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return v
}

func atofOr(s string, def float64) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return def
	}
	return v
}

func (a *App) collectParams() (Params, error) {
	p := Params{
		StartR:    atoiOr(a.lnStartR.Text(), 0),
		StartG:    atoiOr(a.lnStartG.Text(), 0),
		StartB:    atoiOr(a.lnStartB.Text(), 0),
		StepR:     atoiOr(a.lnStepR.Text(), 10),
		StepG:     atoiOr(a.lnStepG.Text(), 10),
		StepB:     atoiOr(a.lnStepB.Text(), 10),
		MaxGray:   atoiOr(a.lnMaxGray.Text(), 255),
		APL:       atofOr(a.lnAPL.Text(), 1.0),
		SettleMs:  atoiOr(a.lnSettle.Text(), 300),
		SavePath:  strings.TrimSpace(a.lnPath.Text()),
		ExcelName: strings.TrimSpace(a.lnName.Text()),
	}
	if p.APL <= 0 || p.APL > 4 {
		p.APL = 1.0
	}
	if p.SettleMs < 0 {
		p.SettleMs = 0
	}
	if p.SettleMs > 60000 {
		p.SettleMs = 60000
	}
	if p.ExcelName == "" {
		p.ExcelName = "gamma"
	}
	if p.SavePath == "" {
		p.SavePath = defaultSavePath()
	}
	if idx := a.cmbPort.CurrentIndex(); idx >= 0 {
		p.Port = a.cmbPort.Text()
	}
	if p.Port == "" {
		p.Port = "COM3"
	}

	if p.StepR <= 0 && p.StepG <= 0 && p.StepB <= 0 {
		return p, fmt.Errorf("三个步长不能同时为 0（会死循环）")
	}
	if p.StepR < 0 || p.StepG < 0 || p.StepB < 0 {
		return p, fmt.Errorf("步长不能为负数")
	}
	if p.MaxGray > 255 {
		p.MaxGray = 255
	}
	if p.points() == 0 {
		return p, fmt.Errorf("按当前参数一个点都不会扫描（起始灰度已大于最大灰度）")
	}
	return p, nil
}

// ---------------------------------------------------------------- 开始 / 停止
func (a *App) onStart() {
	if a.running.Load() {
		return
	}
	// 另一页（亮度/波形）正在测量时不能抢占同一个串口
	if a.bright != nil && a.bright.busy.Load() {
		walk.MsgBox(a.mw, "提示", "「亮度 / 波形」页正在测量，请先停止它", walk.MsgBoxIconWarning)
		return
	}
	p, err := a.collectParams()
	if err != nil {
		walk.MsgBox(a.mw, "参数错误", err.Error(), walk.MsgBoxIconWarning)
		return
	}
	a.params = p

	ser, err := a.getSerial(p.Port, DefaultLineCfg())
	if err != nil {
		walk.MsgBox(a.mw, "串口打开失败", err.Error(), walk.MsgBoxIconError)
		a.logf("打开串口失败：%v", err)
		return
	}

	a.rows = nil
	a.stopFlag.Store(false)
	a.running.Store(true)
	a.btnStart.SetEnabled(false)
	a.btnStop.SetEnabled(true)
	a.teLog.SetText("")
	a.logf("串口 %s 已打开（%d 8N1）", p.Port, baudRate)

	go a.scanLoop(p, ser)
}

func (a *App) onStop() {
	if !a.running.Load() {
		return
	}
	a.stopFlag.Store(true)
	a.logf("已请求停止，等待当前点结束…")
}

func (a *App) finish(msg string) {
	a.running.Store(false)
	a.ui(func() {
		a.btnStart.SetEnabled(true)
		a.btnStop.SetEnabled(false)
		a.lblStatus.SetText(msg)
	})
}

// ---------------------------------------------------------------- 扫描主流程
func (a *App) scanLoop(p Params, ser *Serial) {
	var sw *scanWindow
	// 无论正常收尾、中途 break 还是 panic，都必须关掉全屏窗口和串口，
	// 否则用户会被一块纯色窗口挡在那儿动不了。
	defer func() {
		if r := recover(); r != nil {
			a.logf("内部错误：%v", r)
		}
		if sw != nil {
			a.ui(func() { sw.close() })
		}
		// 串口是两页共用的句柄，这里只把设备退回可设置状态，不关端口
		_, _ = ser.WriteRead("COM,0", 3*time.Second)
		// 把主窗口拉回前台，别让用户找不着
		a.ui(func() {
			if h := a.mw.Handle(); h != 0 {
				win.ShowWindow(h, win.SW_RESTORE)
				win.SetForegroundWindow(h)
			}
		})
	}()

	// 1) 初始化指令
	//
	// 开头必须是 COM,0 → COM,1 → FCS,0,0 → MMS,0 这四步：
	//   - COM,0 先把状态归零。如果上次「亮度/波形」页测完波形没退远程，
	//     直接发 COM,1 会被判 ER10，后面整串设置全废。
	//   - FCS,0,0 + MMS,0 把测量模式从「波形 FCS,2 + 仅闪烁 MMS,2」掰回
	//     「FMA + 同时测量」。不掰回来，MES,1 回的是闪烁数据，
	//     里面没有 CIE-x / CIE-y / 亮度，扫描表格会整列全是 error。
	//
	// 这几条里 COM,0 与 FCS/MMS 允许失败（部分固件不认），
	// 只要 COM,1 通了就能继续；真测不出数时看日志再定位。
	initCmds := []struct {
		cmd  string
		soft bool
	}{
		{"COM,0", true},   // 状态归零
		{"COM,1", false},  // 进入远程
		{"FCS,0,0", true}, // 掰回 FMA 模式
		{"MMS,0", true},   // 同时测量
		{scsCommand, true},
		{"FSC,1", true},
		{"OPR,1", true},
		{"MDS,0", true},
		{"MCH,0", true},
		{"LUS,1", true},
	}
	for _, it := range initCmds {
		resp, err := ser.WriteRead(it.cmd, 2*time.Second)
		switch {
		case err != nil && resp == "":
			if it.soft {
				a.logf("[初始化] %-12s -> 无应答（%v，可选命令，继续）", it.cmd, err)
			} else {
				a.logf("[初始化] %-12s -> 无应答（%v）", it.cmd, err)
			}
		case err != nil:
			a.logf("[初始化] %-12s -> %s（%v）", it.cmd, resp, err)
		default:
			a.logf("[初始化] %-12s -> %s", it.cmd, resp)
		}
		// COM,1 必须成功，否则后面全是空转
		if !it.soft && err != nil && resp == "" {
			a.logf("初始化失败：%s 无应答，串口可能不通或探头未上电", it.cmd)
			a.finish("初始化失败（串口无应答）")
			return
		}
	}

	a.logf("[初始化] ZRC 零校准，等待 4 秒…")
	if err := ser.WriteOnly("ZRC"); err == nil {
		a.logf("[初始化] ZRC 已发送")
	}
	time.Sleep(4 * time.Second)

	// 2) 打开全屏纯色窗口
	// 必须在 UI 线程创建：窗口若建在后台 goroutine 的线程上，
	// 那个线程没有消息循环，WM_PAINT 永远没人处理，画面不会刷新。
	var werr error
	ok := a.uiSync(func() {
		sw, werr = newScanWindow(a.mw, p.APL)
	}, 10*time.Second)
	if !ok || werr != nil {
		msg := "创建全屏窗口失败"
		if werr != nil {
			msg = fmt.Sprintf("创建全屏窗口失败：%v", werr)
		} else if !ok {
			msg = "创建全屏窗口超时"
		}
		a.logf("%s", msg)
		a.finish("全屏窗口创建失败")
		sw = nil
		return
	}

	total := p.points()
	a.logf("开始扫描，共 %d 点（步长 R%d/G%d/B%d，上限 %d）", total, p.StepR, p.StepG, p.StepB, p.MaxGray)

	r, g, b := p.StartR, p.StartG, p.StartB
	idx := 0
	first := true
	consecFail := 0

	for maxInt(r, g, b) <= p.MaxGray {
		if a.stopFlag.Load() {
			a.logf("用户停止，已采集 %d 点", idx)
			break
		}
		rr, gg, bb := clamp255(r), clamp255(g), clamp255(b)

		// 铺色：同步等待画面真正刷到屏幕后再测量
		if !a.uiSync(func() {
			sw.setColor(byte(rr), byte(gg), byte(bb))
		}, 3*time.Second) {
			a.logf("界面刷新超时，停止扫描")
			break
		}

		if first {
			time.Sleep(3 * time.Second) // 首个画面等显示稳定
			first = false
		}
		// 切换灰阶 → 触发采集 的间隔，由界面「切换等待ms」控制。
		// 面板响应慢、探头积分时间长时需要调大；调太小会测到上一帧，gamma 曲线整体偏移。
		if p.SettleMs > 0 {
			time.Sleep(time.Duration(p.SettleMs) * time.Millisecond)
		}

		if sw.escaped() {
			a.logf("检测到 Esc，停止扫描")
			break
		}

		// 触发测量
		resp, err := ser.WriteRead("MES,1", 2*time.Second)
		row := scanRow{R: rr, G: gg, B: bb}
		if err != nil && resp == "" {
			a.logf("[%d/%d] %3d,%3d,%3d -> 无应答，记 error", idx+1, total, rr, gg, bb)
			row.IsErr = true
			consecFail++
		} else if x, y, lum, ok := parseMeasure(resp); ok {
			row.HasData = true
			row.X, row.Y, row.Lum = x, y, lum
			a.logf("[%d/%d] %3d,%3d,%3d -> x=%.4f y=%.4f L=%.2f", idx+1, total, rr, gg, bb, x, y, lum)
			consecFail = 0
		} else {
			a.logf("[%d/%d] %3d,%3d,%3d -> 解析失败 %q，记 error", idx+1, total, rr, gg, bb, resp)
			row.IsErr = true
			consecFail++
		}

		// 连续多点无有效数据，基本是串口掉线/仪器关机。
		// 继续跑只会把剩下的点全写成 error，及时停手保住已有数据。
		if consecFail >= 5 {
			a.rows = append(a.rows, row)
			a.logf("连续 %d 点无有效数据，判定串口异常，中止扫描（已采 %d 点将保存）", consecFail, len(a.rows))
			break
		}
		a.rows = append(a.rows, row)

		idx++
		a.setProgress(idx, total)
		a.setStatus(fmt.Sprintf("扫描中 %d/%d", idx, total))

		r += p.StepR
		g += p.StepG
		b += p.StepB
	}

	// 3) 关闭全屏 + 串口（defer 负责，这里显式关一次让画面尽快恢复，
	//    重复调用是安全的：Close 内部有 closed 标志保护）
	a.uiSync(func() { sw.close() }, 2*time.Second)

	// 4) 落盘
	if len(a.rows) == 0 {
		a.logf("没有采到任何数据，不生成文件")
		a.finish("已停止（无数据）")
		return
	}

	outPath := a.writeOutput(p)
	if outPath != "" {
		a.setStatus("完成，已保存")
		a.finish("已完成")
	} else {
		a.finish("保存失败")
	}
}

func (a *App) writeOutput(p Params) string {
	if err := os.MkdirAll(p.SavePath, 0755); err != nil {
		a.logf("创建目录失败：%v", err)
		return ""
	}
	ts := time.Now().Format("2006年01月02日_15_04_05")
	base := fmt.Sprintf("%s_%s", p.ExcelName, ts)
	xlsxPath := filepath.Join(p.SavePath, base+".xlsx")

	sh := &XlsxSheet{
		Headers: []string{"灰度R", "灰度G", "灰度B", "CIE-x", "CIE-y", "亮度"},
	}
	for _, r := range a.rows {
		line := []Cell{NumCell(float64(r.R)), NumCell(float64(r.G)), NumCell(float64(r.B))}
		if r.HasData {
			line = append(line, NumCell(r.X), NumCell(r.Y), NumCell(r.Lum))
		} else {
			line = append(line, ErrCell(), ErrCell(), ErrCell())
		}
		sh.Rows = append(sh.Rows, line)
	}

	if err := WriteXlsx(xlsxPath, sh); err != nil {
		a.logf("写 Excel 失败：%v", err)
		csvPath := filepath.Join(p.SavePath, base+".csv")
		if err2 := WriteCsv(csvPath, sh); err2 != nil {
			a.logf("写 CSV 也失败：%v", err2)
			return ""
		}
		a.logf("已改存 CSV：%s", csvPath)
		return csvPath
	}
	errCount := 0
	for _, r := range a.rows {
		if !r.HasData {
			errCount++
		}
	}
	a.logf("已保存：%s（%d 点，其中 %d 点无有效数据）", xlsxPath, len(a.rows), errCount)
	return xlsxPath
}

// parseMeasure 解析 "...,x,y,lum" 形式应答（实现见 internal/core，有单测覆盖）
func parseMeasure(resp string) (x, y, lum float64, ok bool) {
	return core.ParseMeasure(resp)
}

// ============================================================ 全屏纯色窗口
type scanWindow struct {
	mw           *walk.MainWindow
	cw           *walk.CustomWidget
	mu           sync.Mutex
	cr, cg, cb   byte
	areaW, areaH int
	scrW, scrH   int
	closed       bool
	closeCalled  bool
}

func newScanWindow(owner *walk.MainWindow, apl float64) (*scanWindow, error) {
	sw := &scanWindow{}

	err := MainWindow{
		AssignTo: &sw.mw,
		Title:    "扫描显示",
		Visible:  false, // 先建好、改完无边框样式再显示，避免闪一下标题栏
		Layout:   VBox{MarginsZero: true, SpacingZero: true},
		Children: []Widget{
			CustomWidget{
				AssignTo:            &sw.cw,
				ClearsBackground:    true,
				InvalidatesOnResize: true,
				Paint: func(canvas *walk.Canvas, update walk.Rectangle) error {
					sw.paint(canvas, update)
					return nil
				},
				OnKeyDown: func(key walk.Key) {
					if key == walk.KeyEscape {
						sw.mu.Lock()
						sw.closed = true
						sw.mu.Unlock()
					}
				},
			},
		},
	}.Create()
	if err != nil {
		return nil, err
	}

	h := sw.mw.Handle()
	// 去掉标题栏和边框，改成无边框弹出窗口
	style := uint32(win.GetWindowLong(h, win.GWL_STYLE))
	style &^= win.WS_CAPTION | win.WS_THICKFRAME | win.WS_MINIMIZEBOX | win.WS_MAXIMIZEBOX | win.WS_SYSMENU
	style |= uint32(win.WS_POPUP) | uint32(win.WS_VISIBLE)
	win.SetWindowLong(h, win.GWL_STYLE, int32(style))

	scrW := int(win.GetSystemMetrics(win.SM_CXSCREEN))
	scrH := int(win.GetSystemMetrics(win.SM_CYSCREEN))
	win.SetWindowPos(h, win.HWND_TOPMOST, 0, 0, int32(scrW), int32(scrH),
		win.SWP_FRAMECHANGED|win.SWP_SHOWWINDOW)

	sw.scrW, sw.scrH = scrW, scrH
	sw.areaW = int(float64(scrW) * apl)
	sw.areaH = int(float64(scrH) * apl)
	if sw.areaW < 1 {
		sw.areaW = 1
	}
	if sw.areaH < 1 {
		sw.areaH = 1
	}

	win.ShowWindow(h, win.SW_SHOW)
	win.SetForegroundWindow(h)
	sw.mw.SetFocus()

	// Esc 兜底：定时检查窗口是否还活着 + 轮询按键
	go sw.watchEsc()

	return sw, nil
}

// escAsyncState 用 GetAsyncKeyState 全局检测 Esc。
// GetKeyState 只反映本线程消息队列的状态，全屏窗口抢不到焦点时会失灵，
// 这里必须用全局异步状态，用户在哪个窗口按 Esc 都能停。
var procGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")

func escPressed() bool {
	r, _, _ := procGetAsyncKeyState.Call(uintptr(win.VK_ESCAPE))
	return int16(r&0x8000) != 0
}

func (sw *scanWindow) watchEsc() {
	for {
		time.Sleep(100 * time.Millisecond)
		sw.mu.Lock()
		closed := sw.closed
		h := win.HWND(0)
		if sw.mw != nil {
			h = sw.mw.Handle()
		}
		sw.mu.Unlock()

		if closed || h == 0 {
			return
		}
		if escPressed() {
			sw.mu.Lock()
			sw.closed = true
			sw.mu.Unlock()
			return
		}
	}
}

func (sw *scanWindow) escaped() bool {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.closed
}

func (sw *scanWindow) setColor(r, g, b byte) {
	sw.mu.Lock()
	sw.cr, sw.cg, sw.cb = r, g, b
	sw.mu.Unlock()

	cw := sw.cw
	if cw == nil {
		return
	}
	// Invalidate 只标记脏区；UpdateWindow 才立刻派发 WM_PAINT。
	// 而且必须打到 CustomWidget 自己的句柄上——绘色的是它，不是主窗口。
	// 少了这一步，扫描会在画面还没换过去时就开始测量，gamma 数据整体错位。
	_ = cw.Invalidate()
	if h := cw.Handle(); h != 0 {
		win.UpdateWindow(h)
	}
}

func (sw *scanWindow) paint(canvas *walk.Canvas, update walk.Rectangle) {
	sw.mu.Lock()
	cr, cg, cb := sw.cr, sw.cg, sw.cb
	areaW, areaH := sw.areaW, sw.areaH
	scrW, scrH := sw.scrW, sw.scrH
	sw.mu.Unlock()

	bounds := canvas.BoundsPixels()

	// 背景黑
	black, err := walk.NewSolidColorBrush(walk.RGB(0, 0, 0))
	if err == nil {
		canvas.FillRectanglePixels(black, bounds)
		black.Dispose()
	}

	// APL 小于 1 时，纯色块居中显示
	x0 := (scrW - areaW) / 2
	y0 := (scrH - areaH) / 2
	rect := walk.Rectangle{X: x0, Y: y0, Width: areaW, Height: areaH}

	target, err := walk.NewSolidColorBrush(walk.RGB(cr, cg, cb))
	if err != nil {
		return
	}
	defer target.Dispose()
	_ = canvas.FillRectanglePixels(target, rect)
}

func (sw *scanWindow) close() {
	sw.mu.Lock()
	if sw.closeCalled {
		sw.mu.Unlock()
		return
	}
	sw.closeCalled = true
	sw.closed = true
	sw.mu.Unlock()

	if sw.mw != nil {
		sw.mw.Close()
	}
}
