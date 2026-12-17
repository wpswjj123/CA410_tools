package main

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lxn/walk"
)

// ============================================================ GUI 远程控制
// 让界面版本身监听一个 TCP 端口，供 UIS 的 LuaSocket 调用。
// UIS 只需发「开始测量 + 文件名」，其余测量条件（频率/传感器/通道/零点校准等）
// 全部沿用界面上当前设置，由操作员自由调整。

// startRemote 启动 TCP 监听（界面版）
func (a *App) startRemote(addr, dir string) error {
	a.remoteMu.Lock()
	if a.remoteLn != nil {
		a.remoteMu.Unlock()
		return fmt.Errorf("已在监听")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		a.remoteMu.Unlock()
		return err
	}
	a.remoteLn = ln
	if abs, e := filepath.Abs(dir); e == nil {
		dir = abs
	}
	a.remoteDir = dir
	// 记录真实端口，供界面显示「本机IP:端口」
	realPort := ""
	if ta, ok := ln.Addr().(*net.TCPAddr); ok {
		realPort = strconv.Itoa(ta.Port)
	}
	a.remotePort = realPort
	_ = os.MkdirAll(dir, 0755)
	a.remoteMu.Unlock()

	a.log(fmt.Sprintf("[远程] 监听 %s  保存目录 %s", addr, dir))

	// 列出本机全部 IPv4，方便换电脑/换网口后直接取用
	ips := localIPv4s()
	if len(ips) == 0 {
		a.log("[远程] 未检测到可用 IPv4 地址（网络未连接？）")
	} else {
		a.log("[远程] 本机 IPv4：" + strings.Join(ips, "  "))
		for _, ip := range ips {
			a.log(fmt.Sprintf("[远程]   UIS 填 %s:%s", ip, realPort))
		}
	}

	go func(l net.Listener) {
		for {
			conn, e := l.Accept()
			if e != nil {
				return
			}
			go a.handleRemote(conn)
		}
	}(ln)
	return nil
}

// stopRemote 停止监听
func (a *App) stopRemote() {
	a.remoteMu.Lock()
	ln := a.remoteLn
	a.remoteLn = nil
	a.remoteMu.Unlock()
	if ln != nil {
		ln.Close()
		a.log("[远程] 已停止监听")
	}
}

// handleRemote 处理单个连接
func (a *App) handleRemote(conn net.Conn) {
	defer conn.Close()
	// 记录连接来源：用于区分"UIS 根本没连上"与"连上了但没应答"。
	// 若 UIS 报 connect fail，而这里没有任何记录，说明请求没到达本机。
	a.log("[远程] 连接来自 " + conn.RemoteAddr().String())
	_ = conn.SetDeadline(time.Now().Add(30 * time.Minute))

	w := bufio.NewWriter(conn)
	r := bufio.NewReader(conn)

	send := func(s string) {
		w.WriteString(s)
		w.WriteString("\n")
	}
	finish := func() {
		send("END")
		w.Flush()
	}

	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.TrimSpace(line)
		if cmd == "" {
			continue
		}
		fields := strings.Fields(cmd)
		verb := strings.ToUpper(fields[0])

		switch verb {
		case "PING":
			send("STATUS OK")
			send("INFO msg=pong")
			send("INFO mode=gui")
			finish()

		case "POLL", "ALIVE":
			// 轻量存活探测：不测量、不碰串口，只回报当前是否在忙。
			// 供 UIS 在采集期间反复调用，用于判断小工具是否卡死。
			busy := a.isBusy()
			st := WaveStat{}
			if res, ok := a.hub.Latest(); ok {
				st = res.Stat
			}
			send("STATUS OK")
			send("INFO alive=1")
			if busy {
				send("INFO busy=1")
			} else {
				send("INFO busy=0")
			}
			send(fmt.Sprintf("INFO lastpoints=%d", st.N))
			send(fmt.Sprintf("INFO lastpp=%.6f", st.PP))
			send(fmt.Sprintf("INFO lastflicker=%.4f", st.Flicker))
			finish()

		case "WAIT", "WAITIDLE", "SYNC":
			// 核心：只有当前没有任务在跑时才应答。
			// 测量期间连接会一直挂着（UIS 的 receive 因此阻塞），
			// 测量一结束立刻回应 —— 相当于给 UIS 自动加了一段等待。
			// 若小工具真的卡死，则永远不会应答，UIS 侧靠 socket 超时脱身。
			t0 := time.Now()
			for a.isBusy() {
				time.Sleep(50 * time.Millisecond)
				if time.Since(t0) > 20*time.Minute {
					break
				}
			}
			st := WaveStat{}
			if res, ok := a.hub.Latest(); ok {
				st = res.Stat
			}
			send("STATUS OK")
			send("INFO idle=1")
			send(fmt.Sprintf("INFO waited_ms=%d", time.Since(t0).Milliseconds()))
			send(fmt.Sprintf("INFO points=%d", st.N))
			send(fmt.Sprintf("INFO pp=%.6f", st.PP))
			send(fmt.Sprintf("INFO flicker=%.4f", st.Flicker))
			finish()

		case "QUIT":
			send("STATUS OK")
			finish()
			return

		case "MEAS", "CSV", "READ":
			req := parseRemoteReq(fields[1:])
			out, code, msg := a.remoteRun(verb == "READ", req)
			if code != 0 {
				send(fmt.Sprintf("STATUS ERR %d", code))
				if msg != "" {
					send("INFO msg=" + msg)
				}
				finish()
				continue
			}
			send("STATUS OK")
			send("INFO mode=" + out.Mode)
			if out.Mode == "xyz" && out.XYZ != nil {
				// 静态 XYZ：给 8 个标量，UIS 侧拿 key=value 直接解析
				send(fmt.Sprintf("INFO X=%.6f", out.XYZ.X))
				send(fmt.Sprintf("INFO Y=%.6f", out.XYZ.Y))
				send(fmt.Sprintf("INFO Z=%.6f", out.XYZ.Z))
				send(fmt.Sprintf("INFO cie_x=%.6f", out.XYZ.CIE_x))
				send(fmt.Sprintf("INFO cie_y=%.6f", out.XYZ.CIE_y))
				send(fmt.Sprintf("INFO Lv=%.6f", out.XYZ.Lv))
				send(fmt.Sprintf("INFO probe=%s", out.XYZ.Probe))
				send(fmt.Sprintf("INFO code=%s", out.XYZ.Code))
			} else {
				send(fmt.Sprintf("INFO wavech=%d", out.WaveCh))
				send(fmt.Sprintf("INFO points=%d", out.Points))
				send(fmt.Sprintf("INFO min=%.6f", out.Stat.Min))
				send(fmt.Sprintf("INFO max=%.6f", out.Stat.Max))
				send(fmt.Sprintf("INFO mean=%.6f", out.Stat.Mean))
				send(fmt.Sprintf("INFO pp=%.6f", out.Stat.PP))
				send(fmt.Sprintf("INFO rms=%.6f", out.Stat.RMS))
				send(fmt.Sprintf("INFO flicker=%.4f", out.Stat.Flicker))
				send(fmt.Sprintf("INFO freq=%.6f", out.Stat.Freq))
			}
			send(fmt.Sprintf("INFO csv=%s", out.CSVPath))
			if req.WantData {
				csvText := ""
				if data, e := os.ReadFile(out.CSVPath); e == nil {
					csvText = string(data)
				}
				for _, l := range strings.Split(strings.ReplaceAll(csvText, "\r\n", "\n"), "\n") {
					if strings.TrimSpace(l) == "" {
						continue
					}
					send("DATA " + l)
				}
			}
			finish()

		default:
			send("STATUS ERR 2")
			send("INFO msg=unknown command")
			finish()
		}
	}
}

type remoteReq struct {
	Name     string
	Mode     string // "wave"（默认）| "xyz"
	Exp      int    // 0 表示不改，沿用界面设置；也可直接给点数（如 1024）
	Freq     string
	Sensor   int // -1 表示不改
	WaveCh   int // -1 表示不改
	Chan     int // -1 表示不改
	Interval int // 0 表示不改
	ZRC      int // -1 不改，0 不做，1 做
	WantData bool
	NoData   bool
}

func parseRemoteReq(args []string) remoteReq {
	// 波形通道默认 Y(1)：UIS 只负责「选通道」，没传 --ch 或传了非法值都按 Y 采。
	// 刻意不沿用界面上那个下拉，避免操作员界面停在哪一路就悄悄改变 UIS 的结果。
	r := remoteReq{Name: "wave", Mode: "", Sensor: -1, WaveCh: 1, Chan: -1, ZRC: -1}
	for i := 0; i < len(args); i++ {
		switch strings.ToLower(args[i]) {
		case "--name", "/name", "--out", "/out", "-n":
			if i+1 < len(args) {
				r.Name = args[i+1]
				i++
			}
		// ---- 测什么 ----
		// --mode xyz 走静态测量；--xyz / --y 也接受（"我只想要 Y"）
		case "--mode", "/mode":
			if i+1 < len(args) {
				r.Mode = normalizeMode(args[i+1])
				i++
			}
		case "--xyz", "/xyz", "--xyzmode", "/xyzmode":
			r.Mode = "xyz"
		case "--wave", "/wave", "--waveform", "/waveform":
			r.Mode = "wave"
		// ---- 波形通道：--ch x|y|z 或 --ch 0|1|2 ----
		case "--ch", "/ch", "--wavech", "/wavech", "--wave-ch", "/wave-ch":
			if i+1 < len(args) {
				if v, ok := parseCh(args[i+1]); ok {
					r.WaveCh = v
				} else {
					r.WaveCh = 1 // 格式不对 → 回落 Y
				}
				i++
			}
		case "--exp", "/exp":
			if i+1 < len(args) {
				if v, e := strconv.Atoi(args[i+1]); e == nil {
					// 兼容两种写法：--exp 10（指数）与 --exp 1024（点数）
					if v > 15 {
						r.Exp = expFromPoints(v)
					} else {
						r.Exp = v
					}
				}
				i++
			}
		case "--points", "/points", "--n", "/n":
			if i+1 < len(args) {
				if v, e := strconv.Atoi(args[i+1]); e == nil {
					r.Exp = expFromPoints(v)
				}
				i++
			}
		case "--freq", "/freq":
			if i+1 < len(args) {
				r.Freq = args[i+1]
				i++
			}
		case "--sensor", "/sensor":
			if i+1 < len(args) {
				if v, e := strconv.Atoi(args[i+1]); e == nil && v >= 0 && v <= 1 {
					r.Sensor = v
				}
				i++
			}
		case "--chan", "/chan", "--calch", "/calch":
			// 校准通道，与波形受光通道区分
			if i+1 < len(args) {
				if v, e := strconv.Atoi(args[i+1]); e == nil && v >= 0 {
					r.Chan = v
				}
				i++
			}
		case "--interval", "/interval", "--ivl", "/ivl":
			if i+1 < len(args) {
				if v, e := strconv.Atoi(args[i+1]); e == nil && v > 0 {
					r.Interval = v
				}
				i++
			}
		case "--zrc", "/zrc":
			r.ZRC = 1
		case "--nozrc", "/nozrc":
			r.ZRC = 0
		case "--data", "/data":
			r.WantData = true
		}
	}
	return r
}

// normalizeMode 把各种写法归一成 "wave" / "xyz"
func normalizeMode(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "xyz", "x", "y", "z", "cie", "static", "点", "三刺激值":
		return "xyz"
	case "wave", "waveform", "波形":
		return "wave"
	}
	return ""
}

// parseCh 解析受光通道：接受 x/y/z 字母或 0/1/2
func parseCh(s string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "x", "0":
		return 0, true
	case "y", "1", "lv", "lum":
		return 1, true
	case "z", "2":
		return 2, true
	}
	return 0, false
}

// expFromPoints 把点数（如 1024）换算成最接近的 2 的指数
func expFromPoints(n int) int {
	if n <= 64 {
		return 6
	}
	e, best := 6, 1<<6
	for i := 6; i <= 15; i++ {
		d := 1<<i - n
		if d < 0 {
			d = -d
		}
		bd := best - n
		if bd < 0 {
			bd = -bd
		}
		if d < bd {
			best, e = 1<<i, i
		}
	}
	return e
}

// remoteRun 触发一次测量（或只导出已有数据），返回 0 表示成功
// 返回值：错误码、错误信息、点数、CSV 路径、本轮统计、CSV 全文
// 所有返回内容都只来自「本轮」测量，绝不混入上一次的结果。
func (a *App) remoteRun(readOnly bool, req remoteReq) (remoteOut, int, string) {
	a.remoteMu.Lock()
	dir := a.remoteDir
	a.remoteMu.Unlock()

	// 串行化：一次只跑一个远程请求
	a.remoteSeq.Lock()
	defer a.remoteSeq.Unlock()

	if a.ser == nil {
		return remoteOut{}, 3, "serial not open"
	}

	if !readOnly {
		// UIS 采用"只发指令不等结果"的方式，可能在上一轮还没结束时又发来一条。
		// 这里不直接拒绝，而是排队等前一轮完成，避免丢测量。
		waited := 0
		for a.isBusy() {
			time.Sleep(100 * time.Millisecond)
			waited += 100
			if waited > 180000 {
				return remoteOut{}, 5, "busy timeout"
			}
		}
		if waited > 0 {
			a.log(fmt.Sprintf("[远程] 前一次测量占用中，已等待 %.1fs", float64(waited)/1000))
		}

		// 关键：抢占忙碌标志 → 分配本轮代号 → 采集 → 只取本轮结果。
		// 绝不读全局 a.wave：那是"最后一次"的波形，本轮失败时正是旧数据。
		if !atomic.CompareAndSwapInt32(&a.busyFlag, 0, 1) {
			return remoteOut{}, 5, "busy timeout"
		}
		// 先删掉同名旧文件：本轮万一失败，磁盘上不会残留上一次的数据被误读
		name := sanitizeName(req.Name)
		csvPath := filepath.Join(dir, name+".csv")
		_ = os.Remove(csvPath)
		gen := a.newMeasGen()

		// 请求参数覆盖：只把「显式传了」的项写回界面，
		// 其余保持操作员当前的设置，这样 UIS 可以只传差异。
		ov := &measOverride{
			Mode: req.Mode, Freq: req.Freq,
			Sensor: req.Sensor, WaveCh: req.WaveCh, Chan: req.Chan,
			Exp: req.Exp, Interval: req.Interval, ZRC: req.ZRC,
		}
		if ov.Mode == "" {
			ov.Mode = "wave"
		}
		a.mw.Synchronize(func() {
			if req.Exp >= 6 && req.Exp <= 15 {
				a.cmbPoints.SetCurrentIndex(req.Exp - 6)
			}
			if strings.TrimSpace(req.Freq) != "" {
				a.lnFreq.SetText(req.Freq)
			}
			if req.WaveCh >= 0 && req.WaveCh <= 2 && a.cmbWaveCh != nil {
				a.cmbWaveCh.SetCurrentIndex(req.WaveCh)
			}
			if req.Sensor >= 0 && req.Sensor <= 1 {
				a.cmbSensor.SetCurrentIndex(req.Sensor)
			}
			if req.Chan >= 0 {
				_ = a.cmbChan.SetText(strconv.Itoa(req.Chan))
			}
		})

		go a.runMeasure(gen, false, ov)

		if !a.waitGen(gen, 600*time.Second) {
			return remoteOut{}, 6, "measure timeout"
		}

		res, ok := a.snapshotFor(gen)
		if !ok {
			msg := res.Err
			if strings.TrimSpace(msg) == "" {
				msg = "measure failed"
			}
			a.log("[远程] 本轮测量失败，不写 CSV：" + msg)
			return remoteOut{}, 7, msg
		}

		out := remoteOut{Mode: res.Mode, WaveCh: res.WaveCh, Stat: res.Stat, XYZ: res.XYZ}
		var csv string
		if res.Mode == "xyz" && res.XYZ != nil {
			csv = ToCSVXYZ(*res.XYZ)
			out.XYZ = res.XYZ
		} else {
			csv = ToCSV(res.Wave, res.Stat.DtMs)
			out.Points = len(res.Wave)
		}
		out.CSVPath = csvPath
		_ = os.MkdirAll(dir, 0755)
		if err := os.WriteFile(csvPath, []byte(csv), 0644); err != nil {
			return remoteOut{}, 9, "write csv failed"
		}
		a.log(fmt.Sprintf("[远程] CSV 已保存 %s (%s)", csvPath, out.Summary()))
		return out, 0, ""
	}

	// 只读模式（READ）：导出现有结果，但必须是最近一轮成功的那次
	res, ok := a.hub.Latest()
	if !ok {
		return remoteOut{}, 8, "no data"
	}
	name := sanitizeName(req.Name)
	csvPath := filepath.Join(dir, name+".csv")
	out := remoteOut{Mode: res.Mode, WaveCh: res.WaveCh, Stat: res.Stat, XYZ: res.XYZ, CSVPath: csvPath}
	var csv string
	if res.Mode == "xyz" && res.XYZ != nil {
		csv = ToCSVXYZ(*res.XYZ)
	} else {
		if len(res.Wave) == 0 {
			return remoteOut{}, 8, "no waveform data"
		}
		csv = ToCSV(res.Wave, res.Stat.DtMs)
		out.Points = len(res.Wave)
	}
	_ = os.MkdirAll(dir, 0755)
	if err := os.WriteFile(csvPath, []byte(csv), 0644); err != nil {
		return remoteOut{}, 9, "write csv failed"
	}
	a.log(fmt.Sprintf("[远程] CSV 已保存 %s (%s)", csvPath, out.Summary()))
	return out, 0, ""
}

// remoteOut 一次远程请求的结果汇总（供协议层拼 INFO 行）
type remoteOut struct {
	Mode    string
	WaveCh  int
	Points  int
	CSVPath string
	Stat    WaveStat
	XYZ     *XYZResult
}

// Summary 一行人类可读摘要，写日志用
func (o remoteOut) Summary() string {
	if o.Mode == "xyz" && o.XYZ != nil {
		return fmt.Sprintf("XYZ X=%.4f Y=%.4f Z=%.4f x=%.4f y=%.4f Lv=%.4f",
			o.XYZ.X, o.XYZ.Y, o.XYZ.Z, o.XYZ.CIE_x, o.XYZ.CIE_y, o.XYZ.Lv)
	}
	return fmt.Sprintf("%d 点", o.Points)
}

// localIPv4s 枚举本机所有非回环 IPv4 地址（含网卡名），
// 用于换电脑/换网口后快速查到 UIS 该填哪个地址。
func localIPv4s() []string {
	var out []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, e := ifc.Addrs()
		if e != nil {
			continue
		}
		for _, ad := range addrs {
			ipn, ok := ad.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipn.IP.To4()
			if ip4 == nil {
				continue
			}
			// 跳过 APIPA 自动地址，UIS 连不上
			if ip4[0] == 169 && ip4[1] == 254 {
				continue
			}
			out = append(out, fmt.Sprintf("%s (%s)", ip4.String(), ifc.Name))
		}
	}
	return out
}

// localIPv4Only 只返回纯 IP（不带网卡名）
func localIPv4Only() []string {
	var out []string
	for _, s := range localIPv4s() {
		if i := strings.Index(s, " ("); i > 0 {
			out = append(out, s[:i])
		}
	}
	return out
}

// onRemoteToggle 开启/关闭远程监听
func (a *App) onRemoteToggle() {
	a.remoteMu.Lock()
	running := a.remoteLn != nil
	a.remoteMu.Unlock()

	if running {
		a.stopRemote()
		a.btnRemote.SetText("开启")
		a.lblRemote.SetText("未监听")
		return
	}

	addr := strings.TrimSpace(a.lnRemoteAddr.Text())
	if addr == "" {
		addr = "0.0.0.0:7002"
	}
	dir := strings.TrimSpace(a.lnRemoteDir.Text())
	if dir == "" {
		dir = "."
	}
	if err := a.startRemote(addr, dir); err != nil {
		walk.MsgBox(a.mw, "开启监听失败", err.Error(), walk.MsgBoxIconError)
		return
	}
	a.btnRemote.SetText("停止")
	a.lblRemote.SetText("监听中")
}

// onPickDir 选择 CSV 保存目录
func (a *App) onPickDir() {
	dlg := new(walk.FileDialog)
	dlg.Title = "选择 CSV 保存目录"
	dlg.Filter = "所有文件 (*.*)|*.*"
	if ok, err := dlg.ShowBrowseFolder(a.mw); ok && err == nil {
		a.lnRemoteDir.SetText(dlg.FilePath)
		// 若正在监听，同步更新保存目录，无需重启监听
		a.remoteMu.Lock()
		if a.remoteLn != nil {
			a.remoteDir = dlg.FilePath
			_ = os.MkdirAll(dlg.FilePath, 0755)
		}
		a.remoteMu.Unlock()
		a.log("[远程] 保存目录改为 " + dlg.FilePath)
	}
}

// primaryIP 取一个最适合给 UIS 用的地址：
// 优先 192.168.* / 10.* 内网段，排除虚拟网卡常见网段（VMware/VirtualBox）。
func primaryIP() string {
	ips := localIPv4s()
	best := ""
	for _, s := range ips {
		ipStr := s
		name := ""
		if i := strings.Index(s, " ("); i > 0 {
			ipStr = s[:i]
			name = strings.ToLower(strings.Trim(s[i+2:], ")"))
		}
		// 跳过虚拟网卡
		skip := false
		for _, kw := range []string{"vmware", "virtualbox", "vethernet", "loopback", "bluetooth", "tap", "tun"} {
			if strings.Contains(name, kw) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		if strings.HasPrefix(ipStr, "192.168.") {
			return ipStr
		}
		if strings.HasPrefix(ipStr, "10.") && best == "" {
			best = ipStr
		}
		if best == "" {
			best = ipStr
		}
	}
	return best
}

// refreshIPText 把「UIS 该填的地址」写进输入框
func (a *App) refreshIPText() string {
	a.remoteMu.Lock()
	port := a.remotePort
	running := a.remoteLn != nil
	a.remoteMu.Unlock()
	if port == "" {
		port = "7002"
	}
	if !running {
		// 未监听时用输入框里的端口
		if v := strings.TrimSpace(a.lnRemoteAddr.Text()); v != "" {
			if i := strings.LastIndex(v, ":"); i >= 0 {
				port = v[i+1:]
			}
		}
	}
	ip := primaryIP()
	if ip == "" {
		a.lnLocalIPs.SetText("（未检测到网络，请检查网线）")
		return ""
	}
	txt := ip + ":" + port
	a.lnLocalIPs.SetText(txt)
	return txt
}

// onRefreshIP 手动刷新本机地址
func (a *App) onRefreshIP() {
	txt := a.refreshIPText()
	if txt == "" {
		a.log("[远程] 刷新失败：没有可用 IPv4")
		return
	}
	a.log("[远程] 本机可用地址：" + strings.Join(localIPv4s(), "  "))
	a.log("[远程] UIS 填 " + txt)
}

// onCopyIP 复制地址到剪贴板
func (a *App) onCopyIP() {
	txt := strings.TrimSpace(a.lnLocalIPs.Text())
	if txt == "" {
		txt = a.refreshIPText()
	}
	if txt == "" {
		return
	}
	if err := walk.Clipboard().SetText(txt); err != nil {
		a.log("[远程] 复制失败: " + err.Error())
		return
	}
	a.log("[远程] 已复制 " + txt)
	a.setStatus("已复制 " + txt)
}
