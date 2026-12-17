package main

// CA-410 串口封装 —— Win32 overlapped I/O + 常驻读线程。
//
// 相比 v2.0：
//   - 线路参数可配（波特率 / 数据位 / 校验 / 停止位 / 硬件流控），
//     CA-410 出厂常见 38400-8N1，也支持 7E2，这里两种都能设。
//   - 行结束符同时兼容 CR 与 LF：设备回 CR、脚本发 CR，
//     历史上也用过 LF，读的时候两种都当行尾，避免半分帧卡到超时。
//   - 发送默认用 CR（CA-410 手册与已验证工具一致）。

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procRegEnumValue = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegEnumValueW")

const (
	fBinary      = 0x00000001
	fParity      = 0x00000002
	fOutxCtsFlow = 0x00000004
	fDtrEnable   = 0x00000010
	fRtsEnable   = 0x00001000
	fRtsHandshake = 0x00002000
	fRtsMask     = 0x00003000
	fDtrMask     = 0x00000030

	ceRxOver     = 0x0001
	ceOverrun    = 0x0002
	ceRxParity   = 0x0004
	ceFrame      = 0x0008
	ceBreak      = 0x0010
	ceBufferOver = 0x0040
)

// LineCfg 串口线路参数
type LineCfg struct {
	Baud     int
	DataBits int    // 7 / 8
	Parity   string // none / even / odd / mark / space
	StopBits int    // 1 / 2（1.5 仅 5 数据位时合法，这里不暴露）
	Flow     bool   // true = 硬件 RTS/CTS
}

// DefaultLineCfg CA-410 默认：38400 8N1 无流控
func DefaultLineCfg() LineCfg {
	return LineCfg{Baud: 38400, DataBits: 8, Parity: "none", StopBits: 1, Flow: false}
}

func (c LineCfg) String() string {
	p := "N"
	switch strings.ToLower(c.Parity) {
	case "even":
		p = "E"
	case "odd":
		p = "O"
	case "mark":
		p = "M"
	case "space":
		p = "S"
	}
	return fmt.Sprintf("%d-%d%s%d", c.Baud, c.DataBits, p, c.StopBits)
}

type Serial struct {
	h    windows.Handle
	wrTO uint32
	mu   sync.Mutex
	line LineCfg
	closed atomic.Bool

	evRead   windows.Handle
	ovRead   windows.Overlapped
	rbuf     []byte
	rmu      sync.Mutex
	dataCh   chan struct{}
	stopCh   chan struct{}
	stopOnce sync.Once
	rdDone   chan struct{}

	lastErrFlags uint32
}

// OpenSerial 打开串口并启动常驻读线程
func OpenSerial(port string, cfg LineCfg) (*Serial, error) {
	if cfg.Baud <= 0 {
		cfg.Baud = 38400
	}
	if cfg.DataBits != 7 && cfg.DataBits != 8 {
		cfg.DataBits = 8
	}
	if cfg.StopBits != 1 && cfg.StopBits != 2 {
		cfg.StopBits = 1
	}
	s := &Serial{wrTO: 5000, line: cfg}

	p, err := windows.UTF16PtrFromString(`\\.\` + port)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, fmt.Errorf("打开 %s 失败: %w", port, err)
	}
	s.h = h
	if err := windows.SetupComm(h, 65536, 65536); err != nil {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("SetupComm: %w", err)
	}
	to := windows.CommTimeouts{
		ReadIntervalTimeout:         30,
		ReadTotalTimeoutMultiplier:  0,
		ReadTotalTimeoutConstant:    30,
		WriteTotalTimeoutMultiplier: 0,
		WriteTotalTimeoutConstant:   5000,
	}
	_ = windows.SetCommTimeouts(h, &to)

	if err := s.applyLine(); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	if err := s.startReader(); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return s, nil
}

func parityCode(p string) (uint8, bool) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "odd":
		return 1, true
	case "even":
		return 2, true
	case "mark":
		return 3, true
	case "space":
		return 4, true
	}
	return 0, false
}

func (s *Serial) applyLine() error {
	var dcb windows.DCB
	dcb.DCBlength = uint32(unsafe.Sizeof(dcb))
	if err := windows.GetCommState(s.h, &dcb); err != nil {
		return fmt.Errorf("GetCommState: %w", err)
	}
	flags := uint32(fBinary)
	pc, hasParity := parityCode(s.line.Parity)
	if hasParity {
		flags |= fParity
	}
	dcb.Parity = pc
	dcb.ByteSize = uint8(s.line.DataBits)
	if s.line.StopBits == 2 {
		dcb.StopBits = 2 // TWOSTOPBITS
	} else {
		dcb.StopBits = 0 // ONESTOPBIT
	}
	dcb.BaudRate = uint32(s.line.Baud)

	flags &^= fRtsMask | fDtrMask
	flags |= fDtrEnable
	if s.line.Flow {
		flags |= fOutxCtsFlow | fRtsHandshake
	} else {
		flags |= fRtsEnable
	}
	dcb.Flags = flags

	if err := windows.SetCommState(s.h, &dcb); err != nil {
		return fmt.Errorf("SetCommState: %w", err)
	}
	if !s.line.Flow {
		s.forceRTS(true)
	}
	return nil
}

// SetBaud 在线改波特率（主机侧）
func (s *Serial) SetBaud(baud int) error {
	if s.h == 0 {
		return fmt.Errorf("端口未打开")
	}
	s.line.Baud = baud
	return s.applyLine()
}

func (s *Serial) LineCfg() LineCfg { return s.line }

func (s *Serial) forceRTS(on bool) {
	if s.h == 0 {
		return
	}
	fn := uint32(0x0007) // CLRRTS
	if on {
		fn = 0x0006 // SETRTS
	}
	_ = windows.EscapeCommFunction(s.h, fn)
}

func (s *Serial) startReader() error {
	ev, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		return fmt.Errorf("CreateEvent: %w", err)
	}
	s.evRead = ev
	s.rbuf = make([]byte, 0, 131072)
	s.dataCh = make(chan struct{}, 1)
	s.stopCh = make(chan struct{})
	s.rdDone = make(chan struct{})
	go s.readLoop()
	return nil
}

// 常驻读线程：内核始终挂着一个读请求，数据一到立刻入缓冲，不会丢窗口。
func (s *Serial) readLoop() {
	defer close(s.rdDone)
	buf := make([]byte, 16384)
	for {
		select {
		case <-s.stopCh:
			return
		default:
		}

		var n uint32
		ov := &s.ovRead
		*ov = windows.Overlapped{}
		ov.HEvent = s.evRead

		err := windows.ReadFile(s.h, buf, &n, ov)
		if err == nil {
			if n > 0 {
				s.appendBuf(buf[:n])
			}
			continue
		}
		if err != windows.ERROR_IO_PENDING {
			select {
			case <-s.stopCh:
				return
			case <-time.After(30 * time.Millisecond):
			}
			continue
		}
		for {
			r, _ := windows.WaitForSingleObject(s.evRead, 100)
			if r == windows.WAIT_OBJECT_0 {
				break
			}
			select {
			case <-s.stopCh:
				_ = windows.CancelIoEx(s.h, ov)
				var tmp uint32
				_ = windows.GetOverlappedResult(s.h, ov, &tmp, true)
				return
			default:
			}
		}
		if windows.GetOverlappedResult(s.h, ov, &n, false) == nil && n > 0 {
			s.appendBuf(buf[:n])
		}
	}
}

func (s *Serial) appendBuf(b []byte) {
	s.rmu.Lock()
	s.rbuf = append(s.rbuf, b...)
	s.rmu.Unlock()
	select {
	case s.dataCh <- struct{}{}:
	default:
	}
}

func (s *Serial) doWrite(b []byte) (int, error) {
	ov := &windows.Overlapped{}
	ev, e := windows.CreateEvent(nil, 1, 0, nil)
	if e != nil || ev == 0 {
		return 0, fmt.Errorf("CreateEvent: %v", e)
	}
	defer windows.CloseHandle(ev)
	ov.HEvent = ev

	var n uint32
	err := windows.WriteFile(s.h, b, &n, ov)
	if err == nil {
		return int(n), nil
	}
	if err != windows.ERROR_IO_PENDING {
		return int(n), err
	}
	r, _ := windows.WaitForSingleObject(ev, s.wrTO)
	if r != windows.WAIT_OBJECT_0 {
		_ = windows.CancelIoEx(s.h, ov)
		var tmp uint32
		_ = windows.GetOverlappedResult(s.h, ov, &tmp, true)
		return 0, fmt.Errorf("写超时")
	}
	if e := windows.GetOverlappedResult(s.h, ov, &n, false); e != nil {
		return int(n), e
	}
	return int(n), nil
}

// commErrors 读取并清除串口错误标志。
// 不清除的话驱动可能停止投递数据，表现为长时间读取后突然全部超时。
func (s *Serial) commErrors() {
	if s.h == 0 {
		return
	}
	var st windows.ComStat
	var flags uint32
	if e := windows.ClearCommError(s.h, &flags, &st); e == nil {
		s.lastErrFlags = flags
	}
}

func (s *Serial) LastErrFlags() uint32 { return s.lastErrFlags }

func CommErrText(f uint32) string {
	if f == 0 {
		return ""
	}
	var parts []string
	if f&ceRxOver != 0 {
		parts = append(parts, "接收缓冲溢出")
	}
	if f&ceOverrun != 0 {
		parts = append(parts, "硬件溢出")
	}
	if f&ceRxParity != 0 {
		parts = append(parts, "校验错")
	}
	if f&ceFrame != 0 {
		parts = append(parts, "帧错")
	}
	if f&ceBreak != 0 {
		parts = append(parts, "Break")
	}
	if f&ceBufferOver != 0 {
		parts = append(parts, "缓冲溢出")
	}
	if len(parts) == 0 {
		return fmt.Sprintf("0x%X", f)
	}
	return strings.Join(parts, "+")
}

func (s *Serial) dropBuf() {
	s.rmu.Lock()
	s.rbuf = s.rbuf[:0]
	s.rmu.Unlock()
	select {
	case <-s.dataCh:
	default:
	}
}

// takeLine 取出一行：'\r' 或 '\n' 都算行尾，空行跳过。
func (s *Serial) takeLine() (string, bool) {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	for {
		idx := -1
		for i, b := range s.rbuf {
			if b == '\r' || b == '\n' {
				idx = i
				break
			}
		}
		if idx < 0 {
			return "", false
		}
		line := strings.TrimSpace(string(s.rbuf[:idx]))
		s.rbuf = append(s.rbuf[:0], s.rbuf[idx+1:]...)
		if line != "" {
			return line, true
		}
		// 空行（多为 CRLF 的第二个字符）继续找下一行
	}
}

func (s *Serial) Flush() {
	if s.h == 0 || s.closed.Load() {
		return
	}
	_ = windows.PurgeComm(s.h, windows.PURGE_RXCLEAR|windows.PURGE_TXCLEAR)
	s.dropBuf()
}

// WriteRead 发 cmd+CR，读到行尾或超时。
// 超时但有残留内容时，把残留一起返回（err 非 nil），便于上层尽力解析。
func (s *Serial) WriteRead(cmd string, timeout time.Duration) (string, error) {
	if s.h == 0 {
		return "", fmt.Errorf("端口未打开")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropBuf()
	s.commErrors()

	if _, err := s.doWrite([]byte(cmd + "\r")); err != nil {
		return "", err
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if line, ok := s.takeLine(); ok {
			return line, nil
		}
		select {
		case <-s.dataCh:
		case <-time.After(5 * time.Millisecond):
		}
		if s.closed.Load() {
			break
		}
	}
	s.rmu.Lock()
	left := strings.TrimSpace(string(s.rbuf))
	s.rmu.Unlock()
	if left != "" {
		return left, fmt.Errorf("读超时（残留 %d 字符，可能被截断）", len(left))
	}
	return "", fmt.Errorf("读超时无响应")
}

// WriteOnly 只发不等（用于不需要应答的场景）
func (s *Serial) WriteOnly(cmd string) error {
	if s.h == 0 {
		return fmt.Errorf("端口未打开")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.doWrite([]byte(cmd + "\r"))
	return err
}

func (s *Serial) Close() {
	if s.h == 0 || s.closed.Load() {
		return
	}
	s.closed.Store(true)
	if s.stopCh != nil {
		s.stopOnce.Do(func() { close(s.stopCh) })
		select {
		case <-s.rdDone:
		case <-time.After(2 * time.Second):
		}
	}
	_ = windows.PurgeComm(s.h, windows.PURGE_RXCLEAR|windows.PURGE_TXCLEAR)
	if s.evRead != 0 {
		windows.CloseHandle(s.evRead)
		s.evRead = 0
	}
	windows.CloseHandle(s.h)
	s.h = 0
}

// ListPorts 从注册表枚举真实存在的串口，失败则回退 COM1..COM32
func ListPorts() []string {
	var out []string
	var k windows.Handle
	err := windows.RegOpenKeyEx(windows.HKEY_LOCAL_MACHINE,
		windows.StringToUTF16Ptr(`HARDWARE\DEVICEMAP\SERIALCOMM`), 0, windows.KEY_READ, &k)
	if err != nil {
		for i := 1; i <= 32; i++ {
			out = append(out, fmt.Sprintf("COM%d", i))
		}
		return out
	}
	defer windows.RegCloseKey(k)

	for idx := uint32(0); idx < 64; idx++ {
		name := make([]uint16, 256)
		nameLen := uint32(len(name))
		var typ uint32
		r0, _, _ := procRegEnumValue.Call(uintptr(k), uintptr(idx),
			uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&nameLen)),
			0, uintptr(unsafe.Pointer(&typ)), 0, 0)
		if r0 != 0 {
			break
		}
		data := make([]uint16, 256)
		dataLen := uint32(len(data) * 2)
		var dt uint32
		if err := windows.RegQueryValueEx(k, &name[0], nil, &dt,
			(*byte)(unsafe.Pointer(&data[0])), &dataLen); err != nil {
			continue
		}
		if v := windows.UTF16ToString(data); v != "" {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		for i := 1; i <= 32; i++ {
			out = append(out, fmt.Sprintf("COM%d", i))
		}
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			var a, b int
			_, _ = fmt.Sscanf(out[i], "COM%d", &a)
			_, _ = fmt.Sscanf(out[j], "COM%d", &b)
			if b > 0 && a > 0 && b < a {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
