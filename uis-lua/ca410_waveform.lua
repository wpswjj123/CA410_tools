--------------------------------------------------------------------------
-- CA-410 波形测量（XYZ 传感器 / Y 通道亮度波形）
-- 适用：探头直连（USB / RS-232C），不经过 DP
-- 文档：KMSE AA1J-CS.11E  v1.11
--------------------------------------------------------------------------
local CR = string.char(0x0D)   -- 定界符

-- ▼▼ 改成你自己的串口对象（需提供 write(s) 与 read(n)）▼▼
-- 例：local port = serial.open("/dev/ttyUSB0",
--        {baud=38400, databits=7, parity="even", stopbits=2, flow="rtscts"})
local port = ...

--------------------------------------------------------------------------
-- 0. 基础工具
--------------------------------------------------------------------------
local function trim(s) return (s:gsub("^%s+", ""):gsub("%s+$", "")) end

-- 有自定义毫秒计时就换掉这个；os.clock 在多数嵌入式 Lua 里已返回秒
local function now_ms() return os.clock() * 1000 end

-- 发命令（自动补 CR）
local function send(cmd) port:write(cmd .. CR) end

-- 读一行（读满到 CR 为止）
local function readLine(timeout_ms)
  timeout_ms = timeout_ms or 10000
  local buf, t0 = {}, now_ms()
  while true do
    local b = port:read(1)
    if b and #b > 0 then
      if b == CR then return table.concat(buf) end
      buf[#buf + 1] = b
    elseif now_ms() - t0 > timeout_ms then
      return nil, "TIMEOUT"
    end
  end
end

-- 发送 + 收一行，拆出错误码
local function cmd(c, timeout_ms)
  send(c)
  local line, e = readLine(timeout_ms)
  if not line then return nil, e end
  local code, rest = line:match("^([^,]*),?(.*)$")
  return { line = line, code = trim(code), rest = rest }
end

-- 断言 OK00，否则报错
local function must(res, what)
  if not res then error(what .. " : 无响应 / 超时", 2) end
  if res.code ~= "OK00" then
    error(string.format("%s 失败: %s", what, res.code), 2)
  end
  return res
end

-- 按逗号拆一行数值
local function splitComma(s)
  local out = {}
  for x in (s .. ","):gmatch("([^,]*),") do
    local v = trim(x)
    if v ~= "" then out[#out + 1] = trim(v) end
  end
  return out
end

--------------------------------------------------------------------------
-- 1. 数据拆分：兼容「逗号分隔」和「20 位定宽」两种返回
--------------------------------------------------------------------------
local function splitPayload(payload, expect)
  -- 先按逗号试
  local out = {}
  for _, v in ipairs(splitComma(payload)) do
    local n = tonumber(v)
    if n then out[#out + 1] = n end
  end
  if (not expect) or #out == expect then return out end

  -- 条数不对 → 退回 20 字符定宽切片
  out = {}
  local W = 20
  for i = 1, #payload, W do
    local v = trim(payload:sub(i, i + W - 1))
    local n = v ~= "" and tonumber(v)
    if n then out[#out + 1] = n end
  end
  return out
end

--------------------------------------------------------------------------
-- 2. 测量流程
--------------------------------------------------------------------------
local CFG = {
  NSAMPLE_EXP = 10,   -- 采样点数指数：10 -> 2^10 = 1024 点（填 1024 会 ER10）
  INTERVAL    = 1,    -- 采样间隔倍数：1 = 连续采样
  SENSOR      = 1,    -- 受光通道：0=X 1=Y(亮度) 2=Z
  AUTO_MODE   = 0,    -- 0=OFF(用 INTERVAL) 1=ON(跟随 SCS 频率，INTERVAL 被忽略)
  CAL_CH      = 0,    -- 校准通道号
}

local function measureWaveform(cfg)
  cfg = cfg or CFG
  local exp, itv, sen = cfg.NSAMPLE_EXP, cfg.INTERVAL, cfg.SENSOR
  local aut, ch = cfg.AUTO_MODE, cfg.CAL_CH

  must(cmd("COM,1"), "COM,1")
  must(cmd("SCS,4,60.00"), "SCS")          -- INTERNAL 60Hz，按需改
  must(cmd("FCS,2,0"), "FCS")              -- 方法2=波形测量，传感器0=XYZ
  must(cmd("MMS,2"), "MMS")                -- 仅闪烁测量
  must(cmd(string.format("WCS,0,%d,%d,%d,%d", aut, exp, itv, sen)), "WCS")
  must(cmd(string.format("MCH,%d", ch)), "MCH")
  must(cmd("ZRC", 20000), "ZRC")           -- 零点校准，给足超时
  must(cmd("MES,1", 60000), "MES")         -- 执行测量

  -- 取组数 / 频率 / 点数
  local r0 = must(cmd("WDR,0"), "WDR,0")
  local f = splitComma(r0.rest)            -- P1, 16, 2.9296875E+00, 10
  local sets = tonumber(f[2])
  local freq = tonumber(f[3])
  local sexp = tonumber(f[4])
  if not (sets and freq and sexp) then
    error("WDR,0 解析失败: " .. tostring(r0.line))
  end

  local total  = 2 ^ sexp                 -- 总点数
  local perSet = math.floor(total / sets) -- 每组点数

  -- 逐组取数
  local wave, miss = {}, 0
  for i = 1, sets do
    local r = must(cmd("WDR," .. i, 20000), "WDR," .. i)
    local _, payload = r.rest:match("^(P%d+),(.*)$")
    payload = payload or r.rest
    local vals = splitPayload(payload, perSet)
    if #vals ~= perSet then miss = miss + 1 end
    for _, v in ipairs(vals) do wave[#wave + 1] = v end
  end

  must(cmd("COM,0"), "COM,0")

  return {
    probe     = f[1],
    sets      = sets,
    freq      = freq,          -- 帧频率 Hz（总时长 = 1/freq）
    exp       = sexp,
    total     = total,
    wave      = wave,
    badSets   = miss,
  }
end

--------------------------------------------------------------------------
-- 3. 时间换算 + 输出
--------------------------------------------------------------------------
local r = measureWaveform()

local frame_s = 1 / r.freq                  -- 单帧/整段总时长（秒）
local dt_ms   = 1000 / (r.freq * r.total)   -- 每点时间间隔（毫秒）

print(string.format("探头 %s | 组数 %d | 采样频率 %.10f Hz | 指数 %d (共 %d 点)",
  r.probe, r.sets, r.freq, r.exp, r.total))
print(string.format("总时长 %.3f ms | 每点间隔 %.6f ms | 等效采样率 %.1f Hz",
  frame_s * 1000, dt_ms, r.freq * r.total))
print(string.format("实际取到 %d 点%s", #r.wave,
  r.badSets > 0 and ("（有 " .. r.badSets .. " 组点数异常）") or ""))

-- 打印前 8 个点
for i = 1, math.min(8, #r.wave) do
  print(string.format("  [%4d] %.7f  (t=%.3f ms)", i, r.wave[i], (i - 1) * dt_ms))
end

-- 可选：落盘 CSV
-- local fh = io.open("waveform.csv", "w")
-- fh:write("index,time_ms,value\n")
-- for i, v in ipairs(r.wave) do
--   fh:write(string.format("%d,%.6f,%.7f\n", i, (i-1)*dt_ms, v))
-- end
-- fh:close()
