package main

// CA-410 串口工具 —— Win32 串口封装（7E2 + RTS/CTS，可切手动 RTS）

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modAdvapi32       = windows.NewLazySystemDLL("advapi32.dll")
	procRegEnumValue  = modAdvapi32.NewProc("RegEnumValueW")
)

// DCB Flags 位定义
const (
	fBinary        = 0x00000001
	fParity        = 0x00000002
	fOutxCtsFlow   = 0x00000004
	fDtrEnable     = 0x00000010 // fDtrControl = 1 (ENABLE)
	fRtsEnable     = 0x00001000 // fRtsControl = 1 (ENABLE)
	fRtsHandshake  = 0x00002000 // fRtsControl = 2 (HANDSHAKE)
	fRtsMask       = 0x00003000
	fDtrMask       = 0x00000030
)

type Serial struct {
	h      windows.Handle
	rdTO   time.Duration
	wrTO   uint32
	mu     sync.Mutex
	manual atomic.Bool // true = 手动 RTS
	closed atomic.Bool
	baud   int
	dataBits int
	parity   string
	stopBits int
	flow     bool
	lastErrFlags uint32

	// 常驻读线程相关
	evRead     windows.Handle
	ovRead     windows.Overlapped
	rbuf       []byte
	rmu        sync.Mutex
	dataCh     chan struct{}
	stopCh     chan struct{}
	stopOnce   sync.Once
	rdDone     chan struct{}
	readErrCnt uint32
}

// OpenSerial 打开串口。flow=true 用硬件 RTS/CTS 流控。
func OpenSerial(port string, baud, dataBits int, parity string, stopBits int, flow bool) (*Serial, error) {
	s := &Serial{baud: baud, rdTO: 20 * time.Second, wrTO: 5000}
	s.manual.Store(!flow)
	s.dataBits = dataBits
	s.parity = parity
	s.stopBits = stopBits
	s.flow = flow

	p, err := windows.UTF16PtrFromString(`\\.\` + port)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, fmt.Errorf("打开 %s 失败: %w", port, err)
	}
	s.h = h
	_ = windows.SetupComm(h, 65536, 65536)

	to := windows.CommTimeouts{
		ReadIntervalTimeout:         30,
		ReadTotalTimeoutMultiplier:  0,
		ReadTotalTimeoutConstant:    30,
		WriteTotalTimeoutMultiplier: 0,
		WriteTotalTimeoutConstant:   5000,
	}
	_ = windows.SetCommTimeouts(h, &to)

	if err := s.applyLine(dataBits, parity, stopBits, flow); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	if err := s.startReader(); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return s, nil
}

// startReader 启动常驻读线程。
// 内核始终只有一个挂起的读请求在等数据，数据一到立刻进缓冲，
// 彻底避免"每 200ms 取消一次再重发"造成的丢窗口和随机卡顿。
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
			// 立即完成
			if n > 0 {
				s.appendBuf(buf[:n])
			}
			continue
		}
		if err != windows.ERROR_IO_PENDING {
			// 句柄失效（设备拔出等），稍等后重试，避免空转
			select {
			case <-s.stopCh:
				return
			case <-time.After(30 * time.Millisecond):
			}
			atomic.AddUint32(&s.readErrCnt, 1)
			continue
		}

		// 挂起等待，期间只做停止检查
	waitLoop:
		for {
			r, _ := windows.WaitForSingleObject(s.evRead, 100)
			if r == windows.WAIT_OBJECT_0 {
				break waitLoop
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

func parityCode(p string) (uint8, bool) {
	switch p {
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

func (s *Serial) applyLine(dataBits int, parity string, stopBits int, flow bool) error {
	var dcb windows.DCB
	dcb.DCBlength = uint32(unsafe.Sizeof(dcb))
	if err := windows.GetCommState(s.h, &dcb); err != nil {
		return fmt.Errorf("GetCommState: %w", err)
	}

	flags := uint32(fBinary)
	pc, hasParity := parityCode(parity)
	if hasParity {
		flags |= fParity
	}
	dcb.Parity = pc
	dcb.ByteSize = uint8(dataBits)
	dcb.StopBits = uint8(stopBits) // 0=1bit 1=1.5bit 2=2bit
	dcb.BaudRate = uint32(s.baud)

	flags &^= fRtsMask | fDtrMask
	flags |= fDtrEnable
	if flow {
		flags |= fOutxCtsFlow | fRtsHandshake
	} else {
		flags |= fRtsEnable
	}
	dcb.Flags = flags

	if err := windows.SetCommState(s.h, &dcb); err != nil {
		return fmt.Errorf("SetCommState: %w", err)
	}
	if !flow {
		s.forceRTS(true)
	}
	return nil
}

// 切换流控 / 线路参数（热切换波特率也走这里）
func (s *Serial) SetFlow(flow bool, dataBits int, parity string, stopBits int) error {
	if s.h == 0 {
		return fmt.Errorf("端口未打开")
	}
	s.manual.Store(!flow)
	s.flow = flow
	s.dataBits = dataBits
	s.parity = parity
	s.stopBits = stopBits
	return s.applyLine(dataBits, parity, stopBits, flow)
}

func (s *Serial) SetBaud(baud int) error {
	s.baud = baud
	return s.applyLine(s.dataBits, s.parity, s.stopBits, s.flow)
}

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

// SetRTS 仅手动模式生效
func (s *Serial) SetRTS(on bool) {
	if s.h == 0 || !s.manual.Load() {
		return
	}
	s.forceRTS(on)
}

func (s *Serial) SetDTR(on bool) {
	if s.h == 0 {
		return
	}
	fn := uint32(0x0004) // CLRDTR
	if on {
		fn = 0x0005 // SETDTR
	}
	_ = windows.EscapeCommFunction(s.h, fn)
}

func (s *Serial) ModemBits() (cts, dsr bool) {
	if s.h == 0 {
		return
	}
	var m uint32
	if err := windows.GetCommModemStatus(s.h, &m); err != nil {
		return
	}
	return m&0x0010 != 0, m&0x0020 != 0
}

func (s *Serial) Flush() {
	if s.h == 0 || s.closed.Load() {
		return
	}
	_ = windows.PurgeComm(s.h, windows.PURGE_RXCLEAR|windows.PURGE_TXCLEAR)
}

// ---------------------------------------------------------------- IO
func (s *Serial) doWrite(b []byte) (int, error) {
	// OVERLAPPED 必须放在堆上：一旦提交给内核，函数返回前不能失效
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
		// 先取消，再等待取消真正落地，之后才能安全释放 ov / ev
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

func (s *Serial) doRead(p []byte, ms uint32) int {
	// 关键修复：OVERLAPPED 原来放在栈上，超时后 CancelIoEx 是异步的，
	// 函数返回时 ov / 事件句柄已失效，内核却仍可能引用那块内存，
	// 导致读请求错乱、串口"偶发卡死"。改为堆分配 + 等待取消完成。
	ov := &windows.Overlapped{}
	ev, e := windows.CreateEvent(nil, 1, 0, nil)
	if e != nil || ev == 0 {
		return 0
	}
	defer windows.CloseHandle(ev)
	ov.HEvent = ev

	var n uint32
	err := windows.ReadFile(s.h, p, &n, ov)
	if err == nil {
		return int(n)
	}
	if err != windows.ERROR_IO_PENDING {
		return 0
	}
	r, _ := windows.WaitForSingleObject(ev, ms)
	if r != windows.WAIT_OBJECT_0 {
		// 取消并阻塞等待完成，确保内核不再持有 ov
		_ = windows.CancelIoEx(s.h, ov)
		var tmp uint32
		_ = windows.GetOverlappedResult(s.h, ov, &tmp, true)
		return 0
	}
	if windows.GetOverlappedResult(s.h, ov, &n, false) != nil {
		return 0
	}
	return int(n)
}

// CommErrors 读取并清除串口错误标志。
// 必须调用：CE_RXOVER / CE_FRAME 等标志不清除，驱动会一直报错甚至停止投递数据，
// 这是长时间连续读取时"突然卡住"的另一个常见原因。
func (s *Serial) CommErrors() (flags uint32, inQue uint32) {
	if s.h == 0 {
		return 0, 0
	}
	var st windows.ComStat
	var errFlags uint32
	if e := windows.ClearCommError(s.h, &errFlags, &st); e != nil {
		return 0, 0
	}
	return errFlags, st.CBInQue
}

// 错误位定义
const (
	ceRxOver    = 0x0001 // 接收缓冲区溢出
	ceOverrun   = 0x0002 // 硬件溢出
	ceRxParity  = 0x0004 // 校验错
	ceFrame     = 0x0008 // 帧错
	ceBreak     = 0x0010
	ceBufferOver = 0x0040
)

// WriteRead: 清空缓冲 -> 发 cmd+CR -> 读到 CR 或超时
func (s *Serial) WriteRead(cmd string, timeout time.Duration) (string, error) {
	if s.h == 0 {
		return "", fmt.Errorf("端口未打开")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropBuf()

	// 清除累积的串口错误标志（CE_RXOVER/CE_FRAME 等）。
	// 不清的话驱动可能停止投递数据，表现为读一段时间后突然全部超时。
	if ef, _ := s.CommErrors(); ef != 0 {
		s.lastErrFlags = ef
	}

	if _, err := s.doWrite([]byte(cmd + "\r")); err != nil {
		return "", err
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		// 常驻读线程持续把数据追加到 rbuf，这里只需找 CR
		if line, ok := s.takeLine(); ok {
			return line, nil
		}
		// 等到有新数据或超时，不空转
		select {
		case <-s.dataCh:
		case <-time.After(5 * time.Millisecond):
		}
		if s.closed.Load() {
			break
		}
	}
	// 超时：把残留内容返回，便于诊断
	s.rmu.Lock()
	left := string(s.rbuf)
	s.rmu.Unlock()
	buf := left
	if len(buf) > 0 {
		return string(buf), fmt.Errorf("超时（已收到 %d 字节，可能被截断）", len(buf))
	}
	return "", fmt.Errorf("超时无响应")
}

// takeLine 从缓冲中取出一行（以 CR 结尾）
func (s *Serial) takeLine() (string, bool) {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	idx := -1
	for i, b := range s.rbuf {
		if b == '\r' {
			idx = i
			break
		}
	}
	if idx < 0 {
		return "", false
	}
	line := string(s.rbuf[:idx])
	s.rbuf = append(s.rbuf[:0], s.rbuf[idx+1:]...)
	return line, true
}

// dropBuf 清空接收缓冲
func (s *Serial) dropBuf() {
	s.rmu.Lock()
	s.rbuf = s.rbuf[:0]
	s.rmu.Unlock()
	select {
	case <-s.dataCh:
	default:
	}
}

// LastErrFlags 返回最近一次读到的串口错误标志
func (s *Serial) LastErrFlags() uint32 {
	return s.lastErrFlags
}

// CommErrText 把错误标志翻成可读文字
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

func (s *Serial) Close() {
	if s.h == 0 || s.closed.Load() {
		return
	}
	s.closed.Store(true)

	// 先让读线程退出（它会自己取消挂起的读并等内核完成），
	// 之后才能安全关句柄，否则会出现"关闭后仍被引用"的竞态。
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

// ---------------------------------------------------------------- 枚举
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

	// 简单可靠：逐个枚举子值名，再查值
	for idx := uint32(0); idx < 64; idx++ {
		name := make([]uint16, 256)
		nameLen := uint32(len(name))
		var typ uint32
		r0, _, _ := procRegEnumValue.Call(
			uintptr(k), uintptr(idx),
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
