-- Adapted for 3x-ui from MTProxyL lib/nft.sh, commit 64960f346a1f8f8401910b09f385b16b3f461f3d
-- Changes: replace shell-generated defaults with validated Go placeholders.
-- Reliability fixes adapted from MEKO 1.8.10 (2026-12-02); local listeners only.
-- This is not an official MTProxyL or MEKO release.
--[[
MIT License

Copyright (c) 2026 LiafanX

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
]]
-- Zapret2 MTProto fix v3 — MTProxyL
-- Профиль ios+all: обработка всех клиентов на этапе рукопожатия.
-- https://github.com/Liafanx/MTProxyL

local SEQ_SPACE = 4294967296
local DEF_HOLD = @HOLD@
local DEF_TOTAL = @TOTAL@
local DEF_SEG = 1300
local DEF_TSBACK = 120000
local DEF_SEQOFF = 0x40000000
local DEF_HOLDWIN = @HOLD@
local DEF_SH = @CHOP@
local DEF_SHLIMIT = 8192
local DEF_BANNER = "SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu13.5\r\n"
local TAIL_CAP = 8192

-- string.unpack в песочнице nfqws2 недоступен — считаем байты вручную.
local function u32be(d, pos)
	return d:byte(pos) * 16777216 + d:byte(pos + 1) * 65536 + d:byte(pos + 2) * 256 + d:byte(pos + 3)
end

local function u32bin(v)
	v = v % SEQ_SPACE
	return string.char(math.floor(v / 16777216) % 256,
		math.floor(v / 65536) % 256, math.floor(v / 256) % 256, v % 256)
end

-- Shared is_ios_syn is prepended by PrepareMTProtoProfile.

local function ts_shift(dis, delta)
	local tcp = dis.tcp
	if not tcp or not tcp.options then return false end
	local i = find_tcp_option(tcp.options, TCP_KIND_TS)
	if not i then return false end
	local d = tcp.options[i].data
	if not d or #d < 8 then return false end
	local tsval = u32be(d, 1)
	local tsecr = d:sub(5, 8)
	tcp.options[i].data = u32bin(tsval - delta) .. tsecr
	return true
end

local function piece(banner, off, len)
	local s = off == 0 and banner or ""
	if #s >= len then return s:sub(1, len) end
	local fill = "0123456789abcdef"
	local need = len - #s
	local reps = math.ceil(need / #fill)
	return s .. string.rep(fill, reps):sub(1, need)
end

local function fake_desync(desync, dis)
	return {
		dis = dis,
		arg = {},
		ifout = nil,
		fwmark = desync.fwmark,
		tcp_mss = desync.tcp_mss or 1400,
		outgoing = false,
		track = desync.track,
	}
end

local function send_fakes(desync, opt)
	local dis = deepcopy(desync.dis)
	local ok
	if opt.mode == "badseq" then
		dis.tcp.th_seq = (dis.tcp.th_seq + opt.seqoff) % SEQ_SPACE
		ok = true
	else
		ok = ts_shift(dis, opt.tsback)
	end
	if not ok then return 0 end
	dis.payload = ""
	local fake = {
		dis = dis,
		arg = {},
		ifout = desync.ifout,
		fwmark = desync.fwmark,
		tcp_mss = desync.tcp_mss or 1400,
		outgoing = true,
		track = desync.track,
	}
	local sent = 0
	for off = 0, opt.total - 1, opt.seg do
		local len = math.min(opt.seg, opt.total - off)
		if not rawsend_payload_segmented(fake, piece(opt.banner, off, len), off) then break end
		sent = sent + len
	end
	DLOG("paws: sent "..sent.." mode="..opt.mode.." ok="..tostring(ok).." seqoff="..opt.seqoff)
	return sent
end

local function flush_tail(desync, state)
	local list = state.paws_pending
	if not list then return 0 end
	local total = 0
	for i = 1, #list do
		local p = list[i]
		if rawsend_payload_segmented(fake_desync(desync, p.dis), p.dis.payload) then
			total = total + #p.dis.payload
		end
	end
	state.paws_pending = nil
	state.paws_bytes = 0
	return total
end

local function stash(state, dis, payload, seq_off)
	local used = state.paws_bytes or 0
	if used + #payload > TAIL_CAP then return false end
	if not state.paws_pending then state.paws_pending = {} end
	local d = deepcopy(dis)
	d.payload = payload
	d.tcp.th_seq = (d.tcp.th_seq + (seq_off or 0)) % SEQ_SPACE
	table.insert(state.paws_pending, { dis = d })
	state.paws_bytes = used + #payload
	return true
end

function paws(ctx, desync)
	local dis = desync.dis
	local tcp = dis.tcp
	local state = desync.track and desync.track.lua_state
	if not tcp or not state then return VERDICT_PASS end
	local flags = tcp.th_flags
	if bitand(flags, TH_FIN + TH_RST) ~= 0 then return VERDICT_PASS end
	local payload = dis.payload or ""
	local hold = tonumber(desync.arg.hold) or DEF_HOLD
	local mode = desync.arg.mode or "ts"
	local ios_mode = desync.arg.ios or "all"

	if desync.outgoing then
		if bitand(flags, TH_SYN + TH_ACK) == TH_SYN + TH_ACK then
			if state.paws_ios then
				state.paws_sisn = tcp.th_seq
				state.paws_ok = true
				state.paws_ready = true
				DLOG("paws: ios chop only")
				return VERDICT_PASS
			end
			state.paws_client0 = tcp.th_ack
			state.paws_sisn = tcp.th_seq
			local has_ts = tcp.options ~= nil and find_tcp_option(tcp.options, TCP_KIND_TS) ~= nil
			-- Клиентам без TCP-timestamps отправляем внеоконный вариант.
			local effmode = mode
			if mode ~= "chop" and mode ~= "badseq" and not has_ts then effmode = "badseq" end
			state.paws_effmode = effmode
			state.paws_ok = (effmode == "badseq") or (mode == "chop") or has_ts
			DLOG("paws: synack mode="..mode.." eff="..effmode.." ts="..tostring(has_ts))
			if mode == "chop" then state.paws_ready = true; return VERDICT_PASS end
			local hw = tonumber(desync.arg.holdwin) or DEF_HOLDWIN
			if state.paws_ok and hw > 0 then
				tcp.th_win = hw
				state.paws_holdwin = hw
				DLOG("paws: synack win "..hw)
				return VERDICT_MODIFY
			end
			return VERDICT_PASS
		end
		if state.paws_ok and not state.paws_ready and #payload == 0
				and bitand(flags, TH_ACK) ~= 0 then
			local acked = (tcp.th_ack - (state.paws_client0 or 0)) % SEQ_SPACE
			if state.paws_client0 and acked >= hold then
				send_fakes(desync, {
					mode = state.paws_effmode or mode,
					total = tonumber(desync.arg.total) or DEF_TOTAL,
					seg = tonumber(desync.arg.seg) or DEF_SEG,
					tsback = tonumber(desync.arg.tsback) or DEF_TSBACK,
					seqoff = tonumber(desync.arg.seqoff) or DEF_SEQOFF,
					banner = desync.arg.banner or DEF_BANNER,
				})
				state.paws_ready = true
				local sent = flush_tail(desync, state)
				DLOG("paws: tail flushed "..sent)
			end
			return VERDICT_PASS
		end
		if state.paws_ok and state.paws_ready and #payload > 0 and state.paws_sisn then
			local sh = tonumber(desync.arg.sh) or DEF_SH
			local lim = tonumber(desync.arg.shlimit) or DEF_SHLIMIT
			local offset = (tcp.th_seq - (state.paws_sisn + 1)) % SEQ_SPACE
			if sh > 0 and offset < lim then
				for off = 0, #payload - 1, sh do
					if not rawsend_payload_segmented(desync, payload:sub(off + 1, off + sh), off) then
						return VERDICT_PASS
					end
				end
				DLOG("paws: sh chopped "..#payload.." by "..sh.." at "..offset)
				return VERDICT_DROP
			end
		end
		return VERDICT_PASS
	end

	-- iOS в профиле v3: только фрагментация ответа, без придержания и служебного потока.
	if ios_mode ~= "all" and #payload == 0 and bitand(flags, TH_SYN + TH_ACK) == TH_SYN and is_ios_syn(tcp) then
		state.paws_ios = true
		DLOG("paws: ios client")
		return VERDICT_PASS
	end

	-- Входящие данные клиента.
	if #payload == 0 or not state.paws_client0 or not state.paws_ok then return VERDICT_PASS end
	if state.paws_ready then return VERDICT_PASS end
	local offset = (tcp.th_seq - state.paws_client0) % SEQ_SPACE
	if not state.paws_hold then
		if offset ~= 0 or #payload <= hold then return VERDICT_PASS end
		local tail = payload:sub(hold + 1)
		if (state.paws_bytes or 0) + #tail > TAIL_CAP then return VERDICT_PASS end
		local head = payload:sub(1, hold)
		if not rawsend_payload_segmented(desync, head) then return VERDICT_PASS end
		if not stash(state, dis, tail, hold) then return VERDICT_PASS end
		state.paws_hold = true
		DLOG("paws: hold "..hold.." of "..#payload)
		return VERDICT_DROP
	end
	if stash(state, dis, payload, 0) then return VERDICT_DROP end
	state.paws_ready = true
	flush_tail(desync, state)
	return VERDICT_PASS
end
