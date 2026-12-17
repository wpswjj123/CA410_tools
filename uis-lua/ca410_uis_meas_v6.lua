function CA410_MEAS(name, ch)
 TIME.DELAY(50)
 local HOST = "192.168.10.2"
 local PORT = 7002
 local sock = socket.tcp4()
 if name == nil then
 name = "wave_" .. tostring(os.time())
 end
 local c = "Y"
 if type(ch) == "string" then
 local u = string.upper(string.gsub(ch, "%s", ""))
 if u == "X" or u == "Y" or u == "Z" then c = u end
 end
 sock:settimeout(3)
 if not sock:connect(HOST, PORT) then
 sock:close()
 MSG.PRINTLN("[CA410] connect fail " .. HOST .. ":" .. tostring(PORT))
 return false
 end
 sock:send("MEAS --name " .. tostring(name) .. " --ch " .. c .. "\n")
 sock:close()
 MSG.PRINTLN("[CA410] sent name=" .. tostring(name) .. " ch=" .. c)
 return true
end
