# CA410_tools

TCL 华星光学设计部用的两款 CA-410 光度探头小工具（Windows 单文件 GUI，免安装）+ 配套 UIS Lua 脚本。

CA-410 是 Konica Minolta 的显示分析仪，走 RS-232C/USB 串口，命令为 ASCII 行协议（`COM,1` / `SCS` / `FCS` / `MMS` / `WCS` / `MES` / `WDR` ...）。

---

## 目录结构

```
CA410_tools/
├── ca410-wavetool/                # 波形 / XYZ 测量工具（含 UIS 远程控制）
│   ├── CA410Tool_v1.3.exe         # 成品：Win64 单文件，免安装
│   └── src/                       # Go 源码（walk GUI）
├── gamma-scantool/                # 灰阶扫描采集工具
│   ├── GammaScanTool_v2.3.exe     # 成品：Win64 单文件，免安装
│   └── src/                       # Go 源码（walk GUI）
├── uis-lua/                       # 贴进 UIS 的 Lua 脚本
└── docs/                          # 使用说明
```

---

## 一、CA410Tool（波形 / XYZ）

测 CA-410 的**亮度波形**（可切换 X / Y / Z 三刺激值任一路），也能做**静态 XYZ 测量**；
内置 TCP 监听，供 UIS 的 LuaSocket 远程触发。

### 两条测量流程（别混）

| 用途 | 命令序列 |
|---|---|
| 波形（Y 通道 1024 点为例） | `COM,1` → `SCS,4,60.00` → `FCS,2,0` → `MMS,2` → `WCS,0,0,10,1,1` → `MCH,0` → `(ZRC)` → `MES,1` → `WDR,0` → `WDR,1..N` → `COM,0` |
| 静态 XYZ | `COM,1` → `SCS,4,60.00` → `FCS,0,0` → `MMS,0` → `MCH,0` → `(ZRC)` → `MES,1` → `COM,0` |

要点：

- **`FCS` / `MMS` 的模式残留**：测波形会把探头切到 `FCS,2` + `MMS,2`，之后若直接 `MES,1`，
  回报的是闪烁数据，没有 CIE-x/CIE-y/亮度三段。所以静态测量必须先用
  `FCS,0,0` + `MMS,0` 掰回来。
- **`WCS` 参数顺序**：`WCS,<固定0>,<自动设定>,<点数指数>,<组间隔>,<受光通道>`，
  受光通道 `0=X 1=Y(亮度) 2=Z`。一次只回一路，三路要测三遍。
- **静态 XYZ 由 CIE 换算**：`Y = Lv`，`X = Lv·x/y`，`Z = Lv·(1-x-y)/y`。
  应答第 4/5/6 段是 CIE-x / CIE-y / 亮度（与 UIS 现场脚本 `parts[3..5]` 一致）。
- **`OK04`** = 测量执行了但亮度低于可测范围，数据是 `-99999999` 占位值。
  通信层面要接受（否则低亮度直接测不了），数据层面必须拦下不写盘。
- **`WDR,0` 单独发必报 ER10**：WDR 只读内存里上一次结果，必须先 `MES`。
- 校准通道 `MCH` 必须在 `MES` 之前设。

### UIS 远程控制

界面底部「远程监听」点开启 → 默认 `0.0.0.0:7002`，CSV 落到「保存到」那个目录。

行文本协议（客户端发一行，服务端回多行，末行 `END`）：

```
客户端： PING | WAIT | POLL | MEAS [opts] | READ [opts] | CSV | QUIT
服务端： STATUS OK | STATUS ERR <code>
        INFO key=value
        DATA ...
        END
```

`MEAS` 参数：

| 参数 | 说明 |
|---|---|
| `--name <文件名>` | 输出 CSV 名（不带后缀） |
| `--ch x\|y\|z` | 波形受光通道；**缺省或非法 → Y** |
| `--mode xyz\|wave` | 静态 XYZ / 波形（默认 wave） |
| `--points 1024` | 点数（自动换算指数）；也可 `--exp 10` |
| `--freq 120.00` | 同步频率 |
| `--sensor 0\|1` | 0-XYZ / 1-Flicker |
| `--chan 0..9` | 校准通道 MCH |
| `--zrc` / `--nozrc` | 强制做 / 跳过零点校准 |
| `--data` | 把 CSV 内容一并 `DATA` 回来 |

UIS 侧脚本见 `uis-lua/ca410_uis_meas_v6.lua`，用法：

```lua
CA410_MEAS("waveY01")          -- 默认 Y
CA410_MEAS("waveX01", "X")     -- 指定通道
```

注意：UIS 的 Lua 是封闭沙箱，`os.execute` / `io.popen` / 写文件都被禁，唯一通道是
LuaSocket；脚本按**空行**切块，块内不能有空行，且不能有中文。

### 从源码构建（Linux 交叉编译 Windows 单文件）

```bash
cd ca410-wavetool/src
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 \
  go build -trimpath -ldflags "-H=windowsgui -s -w" -o CA410Tool.exe .
```

依赖：`github.com/lxn/walk`（GUI）+ `golang.org/x/sys`（直接调 Win32 串口 API）。
`rsrc_windows_amd64.syso` 已随源码提交（Common Controls v6 manifest + PerMonitorV2 DPI，
缺它 walk 的 ToolTip 会在启动时 panic）。

---

## 二、GammaScanTool（灰阶扫描采集）

原生 Windows 单文件程序，用于 CA-410 的**灰阶扫描采集**、**亮度测量**、**亮度波形测量**，
结果可导出 Excel（xlsx）。两页共用同一条串口，互斥使用。

同样支持波形通道 X / Y / Z 切换（v2.3 起），并有「标准命令流」「常用指令」面板便于现场排查。

构建方式同上：

```bash
cd gamma-scantool/src
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 \
  go build -trimpath -ldflags "-H=windowsgui -s -w" -o GammaScanTool.exe .
```

---

## 三、文档

- `docs/CA410Tool_v1.3_使用说明.md`
- `docs/GammaScanTool_v2.3_使用说明.md`

---

## 说明

- 程序未做代码签名，首次运行 Windows 可能弹「已保护你的电脑」，点「更多信息」→「仍要运行」。
- CA-410 默认串口参数：**38400 / 7 数据位 / 偶校验 / 2 停止位**；
  很多 USB 转串口芯片没真正接出 RTS/CTS，默认关闭硬件流控，改 RTS 常高。
