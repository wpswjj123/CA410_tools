# CA-410 串口工具 v1.3 使用说明

## 一、这版加了什么

1. **「▶ 测 XYZ」按钮**（静态测量）
   - `COM,1 → SCS → FCS,0,0(FMA) → MMS,0(同时测) → MCH → (ZRC) → MES,1`
   - 从应答第 4/5/6 段取 CIE-x / CIE-y / 亮度，换算：`Y=Lv`，`X=Lv·x/y`，`Z=Lv·(1-x-y)/y`
   - 结果显示在底部一行；「导出CSV / 复制数据」自动跟随最近一轮

2. **波形通道可选 X / Y / Z**
   - 下拉「波形通道」：`0-X` / `1-Y(亮度)` / `2-Z`（默认 Y）
   - 命令：`WCS,0,<auto>,<指数>,<间隔>,<受光通道>`

3. **UIS 侧：`CA410_MEAS(name, ch)` 只用来选通道**
   - 传 `"X"` / `"Y"` / `"Z"` 就采对应通道（大小写、空格都容忍）
   - **不传，或传了非法值 → 一律按 Y（亮度）**
   - 发送内容：`MEAS --name <文件名> --ch <X|Y|Z>`

## 二、UIS 用法（每块单独执行，块内不能有空行）

```lua
CA410_MEAS("waveY01")
```
```lua
CA410_MEAS("waveX01", "X")
```
```lua
CA410_MEAS("waveZ01", "z")
```

通道默认 Y，所以老脚本只传 name 时行为不变。

## 三、远程协议参考

参数：
- `--name <文件名>`（不带后缀，CSV 落在工具设置那个目录）
- `--ch x|y|z|0|1|2`（缺省或非法 → Y=1）
- `--mode xyz|wave`、`--points 1024`、`--exp 10`、`--freq 120.00`、
  `--sensor 0|1`、`--chan 0..9`、`--zrc` / `--nozrc`、`--data`

回复 INFO：
- 波形：`mode=wave` `wavech=1` `points/min/max/mean/pp/rms/flicker/freq` `csv=<路径>`
- XYZ：`mode=xyz` `X/Y/Z` `cie_x/cie_y/Lv` `probe/code` `csv=<路径>`

## 四、注意

- XYZ 是静态单次测量，结果不留探头，所以 `READ` 只读模式不支持 `mode=xyz`
- 三路波形要测三遍，一次 `WDR` 只回一路
- 低亮度时 `MES,1` 回 `OK04`、亮度是 `-99999999` 占位：工具会明确报「低于可测范围」，不写脏数据
- 自检：分别测 X/Y/Z 三路，`X/(X+Y+Z)`、`Y/(X+Y+Z)` 应与「测 XYZ」的 CIE-x / CIE-y 对得上

## 五、文件

- `CA410Tool_v1.3.exe` — Win64 单文件 GUI，免安装
- `ca410_uis_meas_v6.lua` — 贴进 UIS 的 CA410_MEAS（ASCII only，无空行）
