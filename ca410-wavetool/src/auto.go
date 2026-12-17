package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// AutoOpts 命令行模式参数
type AutoOpts struct {
	Port     string
	Baud     int
	DataBits int
	Parity   string
	StopBits int
	Flow     bool
	Mode     string // wave | xyz
	Freq     string
	Sensor   int
	WaveCh   int // 受光通道：0=X 1=Y 2=Z
	Exp      int
	Interval int
	Chan     int
	DoZRC    bool
	ReadOnly bool
	NoWait   bool
	Out      string
	Log      string
	Timeout  time.Duration
}

// wantAuto 判断是否为命令行模式
func wantAuto(args []string) bool {
	for _, a := range args {
		if a == "--auto" || a == "/auto" {
			return true
		}
	}
	return false
}

func parseAutoArgs(args []string) (*AutoOpts, error) {
	o := &AutoOpts{
		Port:     "COM5",
		Baud:     38400,
		DataBits: 7,
		Parity:   "even",
		StopBits: 2,
		Flow:     false,
		Mode:     "wave",
		Freq:     "60.00",
		Sensor:   0,
		WaveCh:   1,
		Exp:      10,
		Interval: 1,
		Chan:     0,
		DoZRC:    true,
		Timeout:  60 * time.Second,
	}
	get := func(i int) string {
		if i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	// expFromPoints 把用户点位数（如 1024）换算成 2 的指数，取最接近的 2 的幂
	expFromPoints := func(n int) int {
		if n <= 1 {
			return 6
		}
		e := 6
		best := 1 << 6
		for i := 6; i <= 15; i++ {
			d := (1 << i) - n
			if d < 0 {
				d = -d
			}
			bd := best - n
			if bd < 0 {
				bd = -bd
			}
			if d < bd {
				best = 1 << i
				e = i
			}
		}
		return e
	}
	for i := 0; i < len(args); i++ {
		a := strings.ToLower(strings.TrimSpace(args[i]))
		switch a {
		case "--port", "/port":
			o.Port = get(i)
			i++
		case "--baud", "/baud":
			if v, e := strconv.Atoi(get(i)); e == nil {
				o.Baud = v
			}
			i++
		case "--data", "/data":
			if v, e := strconv.Atoi(get(i)); e == nil {
				o.DataBits = v
			}
			i++
		case "--parity", "/parity":
			o.Parity = strings.ToLower(get(i))
			i++
		case "--stop", "/stop":
			if v, e := strconv.Atoi(get(i)); e == nil {
				o.StopBits = v
			}
			i++
		case "--flow", "/flow":
			o.Flow = true
		case "--mode", "/mode":
			if m := normalizeMode(get(i)); m != "" {
				o.Mode = m
			}
			i++
		case "--xyz", "/xyz":
			o.Mode = "xyz"
		case "--wave", "/wave":
			o.Mode = "wave"
		case "--ch", "/ch", "--wavech", "/wavech":
			if v, ok := parseCh(get(i)); ok {
				o.WaveCh = v
			}
			i++
		case "--freq", "/freq":
			o.Freq = get(i)
			i++
		case "--sensor", "/sensor":
			if v, e := strconv.Atoi(get(i)); e == nil {
				o.Sensor = v
			}
			i++
		case "--exp", "/exp":
			if v, e := strconv.Atoi(get(i)); e == nil {
				o.Exp = v
			}
			i++
		case "--points", "/points", "--n", "/n", "--count", "/count":
			if v, e := strconv.Atoi(get(i)); e == nil {
				o.Exp = expFromPoints(v)
			}
			i++
		case "--interval", "/interval":
			if v, e := strconv.Atoi(get(i)); e == nil {
				o.Interval = v
			}
			i++
		case "--chan", "/chan":
			if v, e := strconv.Atoi(get(i)); e == nil {
				o.Chan = v
			}
			i++
		case "--nozrc", "/nozrc":
			o.DoZRC = false
		case "--readonly", "/readonly":
			o.ReadOnly = true
		case "--nowait", "/nowait":
			o.NoWait = true
		case "--out", "/out":
			o.Out = get(i)
			i++
		case "--log", "/log":
			o.Log = get(i)
			i++
		}
	}
	if o.Out == "" {
		return nil, fmt.Errorf("missing --out <csv path>")
	}
	if o.Exp < 6 || o.Exp > 15 {
		o.Exp = 10
	}
	if o.Interval < 1 || o.Interval > 100 {
		o.Interval = 1
	}
	return o, nil
}

// runAuto 无界面执行一次完整测量并落盘
func runAuto(args []string) int {
	o, err := parseAutoArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "arg error:", err)
		return 2
	}

	var logBuf strings.Builder
	var logFH *os.File
	if o.Log != "" {
		// 自动创建日志所在目录，避免因目录不存在而静默失败
		_ = os.MkdirAll(filepath.Dir(o.Log), 0755)
		// 实时落盘，便于外部监控进度
		logFH, _ = os.OpenFile(o.Log, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	}
	logf := func(format string, a ...interface{}) {
		line := fmt.Sprintf(format, a...)
		full := time.Now().Format("15:04:05.000") + "  " + line
		fmt.Println(full)
		logBuf.WriteString(full)
		logBuf.WriteString("\r\n")
		if logFH != nil {
			logFH.WriteString(full + "\r\n")
			logFH.Sync()
		}
	}
	flushLog := func() {
		if logFH != nil {
			logFH.Sync()
			logFH.Close()
			logFH = nil
		}
	}
	defer flushLog()

	logf("auto mode: port=%s baud=%d data=%d parity=%s stop=%d flow=%v",
		o.Port, o.Baud, o.DataBits, o.Parity, o.StopBits, o.Flow)
	logf("params: mode=%s freq=%s sensor=%d wavech=%d exp=%d(%dpt) interval=%d chan=%d zrc=%v",
		o.Mode, o.Freq, o.Sensor, o.WaveCh, o.Exp, 1<<o.Exp, o.Interval, o.Chan, o.DoZRC)

	// 先删旧文件，避免 UIS 读到上一次的结果
	_ = os.Remove(o.Out)

	ser, err := OpenSerial(o.Port, o.Baud, o.DataBits, o.Parity, o.StopBits, o.Flow)
	if err != nil {
		logf("open serial failed: %v", err)
		flushLog()
		return 3
	}
	defer ser.Close()

	// 探头模式下 COM 命令非必需，全程不发，避免残留 remote 状态影响 UIS
	fail := func(step, cmd, resp string, e error) int {
		logf("%s failed: cmd=%s resp=[%s] err=%v", step, cmd, resp, e)
		flushLog()
		return 4
	}

	step := func(desc, cmd string, to time.Duration) (string, bool) {
		resp, e := ser.WriteRead(cmd, to)
		logf("%-22s cmd=%-18s resp=[%s]", desc, cmd, trimResp(resp))
		if resp == "" {
			logf("  !! empty response, err=%v", e)
			return resp, false
		}
		// 只认 OK00。OK04 = 亮度超出可测范围（数据为 -99999999 占位），
		// 当成成功会让后面的取数读到探头里残留的上一轮结果。
		if code := firstField(resp); !IsOK(code) {
			logf("  !! device error: %s", resp)
			return resp, false
		}
		return resp, true
	}

	if o.ReadOnly {
		// 静态 XYZ 结果只存在本机内存里，探头端不保存，没法「只读」重取。
		// 直接明确报错，别让下面的 WDR,0 报一个看不懂的 ER10。
		if o.Mode == "xyz" {
			logf("!! READONLY not supported in xyz mode (device does not store static XYZ); run a normal MEAS --mode xyz instead")
			flushLog()
			return 8
		}
		// 只读取设备里已有的测量结果，不改任何测量条件、不触发新测量
		logf("READONLY mode: skip all setup and measurement, read WDR only")
	} else if o.Mode == "xyz" {
		// ================= 静态 XYZ：FCS,0,0 + MMS,0 + MES,1 =================
		// 与波形流程的区别：FCS 用 0（FMA）不是 2（波形），MMS 用 0（同时测）
		// 不是 2（仅闪烁）。只有这样 MES,1 的应答第 4/5/6 段才是
		// CIE-x / CIE-y / 亮度。
		if _, ok := step("1 SCS", "SCS,4,"+o.Freq, 10*time.Second); !ok {
			fail("SCS", "", "", nil)
			return 4
		}
		time.Sleep(30 * time.Millisecond)
		if _, ok := step("2 FCS", "FCS,0,0", 10*time.Second); !ok {
			fail("FCS", "", "", nil)
			return 4
		}
		time.Sleep(30 * time.Millisecond)
		if _, ok := step("3 MMS", "MMS,0", 10*time.Second); !ok {
			fail("MMS", "", "", nil)
			return 4
		}
		time.Sleep(30 * time.Millisecond)
		if _, ok := step("4 MCH", fmt.Sprintf("MCH,%d", o.Chan), 10*time.Second); !ok {
			fail("MCH", "", "", nil)
			return 4
		}
		time.Sleep(30 * time.Millisecond)
		if o.DoZRC {
			resp, e := ser.WriteRead("ZRC", o.Timeout)
			logf("%-22s cmd=%-18s resp=[%s]", "5 ZRC", "ZRC", trimResp(resp))
			if resp == "" || !IsOK(firstField(resp)) {
				logf("  !! zero calibration failed, err=%v", e)
				flushLog()
				return 5
			}
			time.Sleep(200 * time.Millisecond)
		} else {
			logf("5 ZRC skipped")
		}

		resp, e := ser.WriteRead("MES,1", 180*time.Second)
		logf("%-22s cmd=%-18s resp=[%s]", "6 MES", "MES,1", trimResp(resp))
		if resp == "" {
			logf("  !! measurement timeout, err=%v", e)
			flushLog()
			return 6
		}
		if code := firstField(resp); !IsAccepted(code) {
			logf("  !! measurement rejected: %s", resp)
			flushLog()
			return 6
		}
		pcode, probe, cx, cy, clv, okp := ParseCIE(resp)
		if !okp {
			logf("  !! reply has no CIE-x/CIE-y/Lv: %s", trimResp(resp))
			flushLog()
			return 7
		}
		res := XYZResult{Code: pcode, Probe: probe, Lv: clv, CIE_x: cx, CIE_y: cy, Raw: resp}
		if res.Invalid() {
			logf("  !! Lv invalid (-99999999), below measurable range")
			flushLog()
			return 8
		}
		X, Y, Z, okc := DeriveXYZ(cx, cy, clv)
		if !okc {
			logf("  !! bad chromaticity x=%.6f y=%.6f, cannot derive XYZ", cx, cy)
			flushLog()
			return 8
		}
		res.X, res.Y, res.Z = X, Y, Z
		logf("RESULT mode=xyz probe=%s code=%s", probe, pcode)
		logf("RESULT X=%.6f Y=%.6f Z=%.6f x=%.6f y=%.6f Lv=%.6f", X, Y, Z, cx, cy, clv)

		_ = os.MkdirAll(filepath.Dir(o.Out), 0755)
		if err := os.WriteFile(o.Out, []byte(ToCSVXYZ(res)), 0644); err != nil {
			logf("!! write csv failed: %v", err)
			flushLog()
			return 9
		}
		logf("CSV written: %s (XYZ)", o.Out)
		_, _ = ser.WriteRead("COM,0", 5*time.Second)
		flushLog()
		return 0
	} else {
		// 1 同步模式
		if _, ok := step("1 SCS", "SCS,4,"+o.Freq, 10*time.Second); !ok {
			fail("SCS", "", "", nil)
			return 4
		}
		time.Sleep(30 * time.Millisecond)

		// 2 波形测量 + XYZ 传感器
		if _, ok := step("2 FCS", fmt.Sprintf("FCS,2,%d", o.Sensor), 10*time.Second); !ok {
			fail("FCS", "", "", nil)
			return 4
		}
		time.Sleep(30 * time.Millisecond)

		// 3 仅闪烁测量
		if _, ok := step("3 MMS", "MMS,2", 10*time.Second); !ok {
			fail("MMS", "", "", nil)
			return 4
		}
		time.Sleep(30 * time.Millisecond)

		// 4 波形条件
		// 语法：WCS,<固定0>,<自动设定>,<点数指数>,<组间隔>,<受光通道>
		// 受光通道 0=X 1=Y(亮度) 2=Z —— 以前这里把传感器值塞第 1 位、
		// 通道写死 1，默认值恰好拼成合法串才一直没暴露。
		wcs := fmt.Sprintf("WCS,0,0,%d,%d,%d", o.Exp, o.Interval, o.WaveCh)
		if _, ok := step("4 WCS", wcs, 15*time.Second); !ok {
			fail("WCS", "", "", nil)
			return 4
		}
		time.Sleep(30 * time.Millisecond)

		// 5 校准通道
		if _, ok := step("5 MCH", fmt.Sprintf("MCH,%d", o.Chan), 10*time.Second); !ok {
			fail("MCH", "", "", nil)
			return 4
		}
		time.Sleep(30 * time.Millisecond)

		// 6 零点校准（耗时可达数十秒）
		if o.DoZRC {
			resp, e := ser.WriteRead("ZRC", o.Timeout)
			logf("%-22s cmd=%-18s resp=[%s]", "6 ZRC", "ZRC", trimResp(resp))
			if resp == "" || !IsOK(firstField(resp)) {
				logf("  !! zero calibration failed, err=%v", e)
				flushLog()
				return 5
			}
			time.Sleep(200 * time.Millisecond)
		} else {
			logf("6 ZRC skipped")
		}

		// 7 执行测量
		mesTo := 180 * time.Second
		resp, e := ser.WriteRead("MES,1", mesTo)
		logf("%-22s cmd=%-18s resp=[%s]", "7 MES", "MES,1", trimResp(resp))
		if resp == "" {
			logf("  !! measurement timeout, err=%v", e)
			flushLog()
			return 6
		}
		// OK04 = 测量完成但亮度低于可测范围，不是通信失败，
		// 波形流程照常走，无效数据由取数后的占位值校验拦。
		if code := firstField(resp); !IsAccepted(code) {
			logf("  !! measurement rejected: %s", resp)
			flushLog()
			return 6
		}
		if IsBelowRange(firstField(resp)) {
			logf("  !! below measurable range (OK04), waveform may be invalid")
		}
		time.Sleep(80 * time.Millisecond)
	}

	// 8 读组数
	resp0, e := ser.WriteRead("WDR,0", 30*time.Second)
	logf("%-22s cmd=%-18s resp=[%s]", "8 WDR,0", "WDR,0", trimResp(resp0))
	if resp0 == "" || strings.HasPrefix(resp0, "ER") {
		logf("  !! WDR,0 failed, err=%v", e)
		flushLog()
		return 7
	}
	probe, sets, freq, sexp, perr := ParseWDR0(resp0)
	if perr != nil {
		logf("  !! parse WDR,0 failed: %v", perr)
		flushLog()
		return 7
	}
	total := 1 << sexp
	perSet := total / sets
	logf("  probe=%s sets=%d freq=%.10f exp=%d total=%d perSet=%d",
		probe, sets, freq, sexp, total, perSet)

	// 9 逐组取数
	var wave []float64
	bad := 0
	retries := 0
	for i := 1; i <= sets; i++ {
		cmd := fmt.Sprintf("WDR,%d", i)
		r, e2 := ser.WriteRead(cmd, 30*time.Second)
		// 不等待模式下空响应重试一次兜底
		if r == "" && o.NoWait {
			retries++
			logf("  WDR,%d empty, retry once", i)
			time.Sleep(20 * time.Millisecond)
			r, e2 = ser.WriteRead(cmd, 30*time.Second)
		}
		if r == "" {
			logf("  WDR,%d empty, err=%v", i, e2)
			bad++
			continue
		}
		vals, pe := ParseWaveSet(r, perSet)
		if pe != nil {
			logf("  WDR,%d parse warn: %v (chars=%d)", i, pe, len(r))
			bad++
		}
		logf("  WDR,%d chars=%d got=%d expect=%d", i, len(r), len(vals), perSet)
		wave = append(wave, vals...)
		if !o.NoWait {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if retries > 0 {
		logf("nowait: retried %d sets", retries)
	}

	if len(wave) == 0 {
		logf("!! no waveform data collected")
		flushLog()
		return 8
	}

	// 无效占位值校验：低亮度时探头用 -99999999 填充，写成 CSV 没有意义
	if nInv := CountInvalid(wave); nInv > 0 {
		if nInv == len(wave) {
			logf("!! all %d points invalid (-99999999), below measurable range", len(wave))
			flushLog()
			return 8
		}
		logf("WARN %d/%d points invalid (below measurable range)", nInv, len(wave))
	}

	// 10 统计并落盘
	st := Analyze(wave, freq, sexp)
	logf("RESULT points=%d totalMs=%.3f dtMs=%.6f", st.N, st.TotalMs, st.DtMs)
	logf("RESULT min=%.6f max=%.6f mean=%.6f pp=%.6f rms=%.6f flicker=%.4f%%",
		st.Min, st.Max, st.Mean, st.PP, st.RMS, st.Flicker)
	if bad > 0 {
		logf("WARN %d sets abnormal", bad)
	}

	csv := ToCSV(wave, st.DtMs)
	_ = os.MkdirAll(filepath.Dir(o.Out), 0755)
	if err := os.WriteFile(o.Out, []byte(csv), 0644); err != nil {
		logf("!! write csv failed: %v", err)
		flushLog()
		return 9
	}
	logf("CSV written: %s (%d points)", o.Out, len(wave))

	// 防御性退出远程模式
	_, _ = ser.WriteRead("COM,0", 5*time.Second)
	flushLog()
	return 0
}

func trimResp(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\r\n\x00")
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}
