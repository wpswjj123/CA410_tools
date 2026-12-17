package main

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// serveMode TCP 服务模式：供 UIS 的 LuaSocket 调用。
// 用于完全封闭的沙箱环境 —— 既不能 popen 也不能读写文件，
// 但 socket 库可用。
//
// 协议（行文本，\n 结尾）：
//   客户端发:  PING | MEAS | MEAS <opts> | CSV
//   服务端回:  STATUS OK|ERR <code>
//             INFO <key>=<val>       (若干行)
//             DATA <index>,<time_ms>,<value>   (若干行)
//             END
func serveMode(args []string) int {
	addr := "0.0.0.0:7002"
	dir := "."
	// 其余参数（--port / --freq / --exp / --nozrc 等）全部透传给 runAuto
	baseArgs := []string{"--auto"}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--serve", "/serve":
			continue
		case "--addr", "/addr":
			if i+1 < len(args) {
				addr = args[i+1]
				i++
			}
			continue
		case "--dir", "/dir":
			if i+1 < len(args) {
				dir = args[i+1]
				i++
			}
			continue
		}
		baseArgs = append(baseArgs, a)
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Printf("listen %s failed: %v\n", addr, err)
		return 1
	}
	fmt.Printf("CA-410 TCP server listening on %s (dir=%s)\n", addr, dir)
	fmt.Printf("commands: PING | MEAS [opts] | READ [opts] | QUIT\n")
	fmt.Printf("ready - waiting for connections...\n")

	for {
		conn, err := ln.Accept()
		if err != nil {
			continue
		}
		go handleConn(conn, baseArgs, dir)
	}
}

func handleConn(conn net.Conn, baseArgs []string, dir string) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Minute))

	w := bufio.NewWriter(conn)
	r := bufio.NewReader(conn)

	sendLine := func(s string) {
		w.WriteString(s)
		w.WriteString("\n")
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
			sendLine("STATUS OK")
			sendLine("INFO msg=pong")
			sendLine("END")
			w.Flush()

		case "QUIT":
			sendLine("STATUS OK")
			sendLine("END")
			w.Flush()
			return

		case "MEAS", "CSV", "READ":
			// 可选追加参数透传给 runAuto
			extra := fields[1:]
			if verb == "READ" {
				// 只读取设备中已有的波形结果，不改条件、不触发新测量
				extra = append([]string{"--readonly"}, extra...)
			}

			// 单独解析 --out / --name，其余透传
			outName := "wave"
			kept := make([]string, 0, len(extra))
			for i := 0; i < len(extra); i++ {
				switch extra[i] {
				case "--out", "/out", "--name", "/name":
					if i+1 < len(extra) {
						outName = extra[i+1]
						i++
					}
				default:
					kept = append(kept, extra[i])
				}
			}
			extra = kept

			outName = sanitizeName(outName)
			csvPath := filepath.Join(dir, outName+".csv")
			logPath := filepath.Join(dir, outName+".log")
			passArgs := append([]string{}, baseArgs...)
			passArgs = append(passArgs, extra...)
			passArgs = append(passArgs, "--out", csvPath, "--log", logPath)

			code := runAuto(passArgs)
			if code != 0 {
				sendLine(fmt.Sprintf("STATUS ERR %d", code))
				sendLine(fmt.Sprintf("INFO log=%s", logPath))
				sendLine("END")
				w.Flush()
				continue
			}

			data, err := os.ReadFile(csvPath)
			if err != nil {
				sendLine("STATUS ERR 9")
				sendLine("INFO msg=csv read failed")
				sendLine("END")
				w.Flush()
				continue
			}

			lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
			points := 0
			for _, l := range lines {
				if strings.TrimSpace(l) != "" {
					points++
				}
			}
			// 去掉表头
			if points > 0 {
				points--
			}

			sendLine("STATUS OK")
			// 静态 XYZ 的 CSV 是 key,value 两列（一行一个量），不是波形三列。
			// 识别出来单独回报，UIS 侧才能拿到 X/Y/Z。
			isXYZ := len(lines) > 0 && strings.TrimSpace(lines[0]) == "key,value"
			if isXYZ {
				sendLine("INFO mode=xyz")
				for _, l := range lines[1:] {
					l = strings.TrimSpace(l)
					if l == "" {
						continue
					}
					kv := strings.SplitN(l, ",", 2)
					if len(kv) != 2 {
						continue
					}
					switch kv[0] {
					case "X", "Y", "Z", "x", "y", "Lv", "code", "probe":
						sendLine(fmt.Sprintf("INFO %s=%s", kv[0], kv[1]))
					}
				}
			} else {
				sendLine("INFO mode=wave")
				sendLine(fmt.Sprintf("INFO points=%d", points))
			}
			sendLine(fmt.Sprintf("INFO bytes=%d", len(data)))
			sendLine(fmt.Sprintf("INFO csv=%s", csvPath))
			for _, l := range lines {
				if strings.TrimSpace(l) == "" {
					continue
				}
				sendLine("DATA " + l)
			}
			sendLine("END")
			w.Flush()

		default:
			sendLine("STATUS ERR 2")
			sendLine("INFO msg=unknown command")
			sendLine("END")
			w.Flush()
		}
	}
}

var _ = strconv.Itoa

// sanitizeName 清洗文件名：去掉路径分隔符和 Windows 非法字符，
// 确保客户端只能写入服务端 --dir 指定的目录内。
func sanitizeName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "wave"
	}
	// 去掉扩展名（客户端可能传 xxx.csv）
	low := strings.ToLower(s)
	if strings.HasSuffix(low, ".csv") || strings.HasSuffix(low, ".log") {
		s = s[:len(s)-4]
	}
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\', '/', ':', '*', '?', '"', '<', '>', '|', '\r', '\n', '\t':
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		return "wave"
	}
	return out
}
