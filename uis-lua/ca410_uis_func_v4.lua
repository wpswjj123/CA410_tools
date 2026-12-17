-- CA-410 tool comm (UIS Lua)  v1.1  ASCII only, no blank lines.
-- v1.1 changes:
--   1) CA410_MEAS(name, opts) accepts parameters (mode / channel / points / freq / sensor / chan / zrc / data)
--   2) CA410_MEAS_XYZ(name) shortcut: static X/Y/Z measurement, returns table
--   3) CA410_MEAS_WAVE(name, ch) shortcut: waveform of one channel ("x"/"y"/"z")
--   4) reply INFO key=value lines are parsed into a table (no more string slicing)
-- IMPORTANT: HOST/PORT defined ONCE here. Two separate copies caused SYNC to always fail.
CA410_HOST = "192.168.10.21"
CA410_PORT = 7002
CA410_VALID = -99999999
local function ca410_sock()
    local s = socket.tcp4()
    if not s then
        MSG.PRINTLN("[CA410] socket.tcp4 unavailable")
        return nil
    end
    return s
end
local function ca410_connect()
    local sock = ca410_sock()
    if not sock then return nil end
    sock:settimeout(3)
    local t0 = os.clock()
    local ok, err = sock:connect(CA410_HOST, CA410_PORT)
    local dt = os.clock() - t0
    if not ok then
        sock:close()
        MSG.PRINTLN(string.format("[CA410] connect fail %s:%d err=%s elapsed=%.2fs",
            CA410_HOST, CA410_PORT, tostring(err), dt))
        MSG.PRINTLN("[CA410] refused=port closed/firewall  unreachable=wrong IP/no route  timeout=blocked")
        return nil
    end
    return sock
end
-- read all lines until END, also build a key=value map from INFO lines
local function ca410_readall(sock)
    local lines = {}
    local info = {}
    while true do
        local line, e, partial = sock:receive("*l")
        if not line then
            if partial and partial ~= "" then MSG.PRINTLN("[CA410] " .. partial) end
            return lines, info, tostring(e)
        end
        if line == "END" then return lines, info, nil end
        lines[#lines + 1] = line
        MSG.PRINTLN("[CA410] " .. line)
        local k, v = line:match("^INFO%s+([%w_%.%-]+)=(.*)$")
        if k then info[k] = v end
    end
end
local function ca410_verdict(lines)
    local okStatus = false
    local errLine = nil
    for _, line in ipairs(lines) do
        if line:sub(1, 9) == "STATUS OK" then
            okStatus = true
        elseif line:sub(1, 10) == "STATUS ERR" then
            errLine = line
        end
    end
    return okStatus, errLine
end
-- build the MEAS argument string from an options table
local function ca410_buildargs(name, opts)
    local a = { "MEAS", "--name", tostring(name) }
    if type(opts) == "string" then opts = { mode = opts } end
    opts = opts or {}
    if opts.mode then a[#a + 1] = "--mode"; a[#a + 1] = tostring(opts.mode) end
    if opts.ch then a[#a + 1] = "--ch"; a[#a + 1] = tostring(opts.ch) end
    if opts.points then a[#a + 1] = "--points"; a[#a + 1] = tostring(opts.points) end
    if opts.freq then a[#a + 1] = "--freq"; a[#a + 1] = tostring(opts.freq) end
    if opts.sensor ~= nil then a[#a + 1] = "--sensor"; a[#a + 1] = tostring(opts.sensor) end
    if opts.chan then a[#a + 1] = "--chan"; a[#a + 1] = tostring(opts.chan) end
    if opts.zrc == true then a[#a + 1] = "--zrc" end
    if opts.zrc == false then a[#a + 1] = "--nozrc" end
    if opts.data then a[#a + 1] = "--data" end
    return table.concat(a, " ")
end
-- SYNC: wait until tool idle. Returns true/false, never raises.
function CA410_SYNC(timeout)
    local sock = ca410_connect()
    if not sock then return false end
    sock:settimeout(timeout or 300)
    local sent, serr = sock:send("WAIT\n")
    if not sent then
        sock:close()
        MSG.PRINTLN("[CA410] send WAIT fail err=" .. tostring(serr))
        return false
    end
    local lines, info, rerr = ca410_readall(sock)
    sock:close()
    local okStatus, errLine = ca410_verdict(lines)
    if errLine then
        MSG.PRINTLN("[CA410] SYNC tool error: " .. errLine)
        return false
    end
    if not okStatus then
        MSG.PRINTLN("[CA410] SYNC no STATUS err=" .. tostring(rerr))
        return false
    end
    MSG.PRINTLN("[CA410] SYNC ok")
    return true
end
-- SYNC_HARD: raise on failure. MUST use this to actually stop the UIS script.
function CA410_SYNC_HARD(timeout)
    if not CA410_SYNC(timeout) then
        error("[CA410] not ready, abort", 2)
    end
    return true
end
-- MEAS: run one measurement and write CSV.
-- Returns ok, csvPath, info
--   info.mode  = "wave" | "xyz"
--   wave mode  : info.points / min / max / mean / pp / rms / flicker / freq / wavech
--   xyz  mode  : info.X / Y / Z / "cie_x" / "cie_y" / Lv / probe / code
-- opts (all optional):
--   mode="xyz"|"wave"  ch="x"|"y"|"z"|0|1|2   points=1024  freq="60.00"
--   sensor=0|1  chan=0..9  zrc=true|false  data=true
function CA410_MEAS(name, opts, timeout)
    if type(opts) == "number" then opts, timeout = nil, opts end
    local sock = ca410_connect()
    if not sock then return false, nil, nil end
    sock:settimeout(timeout or 600)
    local req = ca410_buildargs(name, opts)
    MSG.PRINTLN("[CA410] send " .. req)
    local ok, serr = sock:send(req .. "\n")
    if not ok then
        sock:close()
        MSG.PRINTLN("[CA410] send MEAS fail err=" .. tostring(serr))
        return false, nil, nil
    end
    local lines, info, rerr = ca410_readall(sock)
    sock:close()
    local okStatus, errLine = ca410_verdict(lines)
    local csv = info.csv
    if errLine then
        MSG.PRINTLN("[CA410] MEAS tool error: " .. errLine)
        return false, csv, info
    end
    if not okStatus then
        MSG.PRINTLN("[CA410] MEAS no STATUS err=" .. tostring(rerr))
        return false, csv, info
    end
    MSG.PRINTLN("[CA410] MEAS ok csv=" .. tostring(csv))
    return true, csv, info
end
-- shortcut: static XYZ (one shot, CIE + derived X/Y/Z)
function CA410_MEAS_XYZ(name, timeout)
    return CA410_MEAS(name, { mode = "xyz" }, timeout)
end
-- shortcut: waveform of a single channel, ch = "x" | "y" | "z" | 0 | 1 | 2
function CA410_MEAS_WAVE(name, ch, points, timeout)
    return CA410_MEAS(name, { mode = "wave", ch = ch or "y", points = points }, timeout)
end
-- usage (paste each block separately in UIS):
-- CA410_SYNC_HARD(300)
-- local ok, csv, info = CA410_MEAS_XYZ("xyz01", 600)
-- if ok then MSG.PRINTLN(string.format("X=%s Y=%s Z=%s Lv=%s", info.X, info.Y, info.Z, info.Lv)) end
-- local ok2, csv2, i2 = CA410_MEAS_WAVE("waveX01", "x", 1024, 600)
-- if ok2 then MSG.PRINTLN("points=" .. tostring(i2.points) .. " pp=" .. tostring(i2.pp)) end
-- local ok3, csv3, i3 = CA410_MEAS("auto01", { mode="wave", ch="y", points=2048, freq="120.00", zrc=false }, 600)
