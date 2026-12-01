-- Adapted for 3x-ui from MTProxyL lib/nft.sh, commit 64960f346a1f8f8401910b09f385b16b3f461f3d
-- Changes: replace shell-generated defaults with validated Go placeholders.
-- This is not an official MTProxyL release.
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
-- Zapret2 MTProto fix v2 — MTProxyL
local win, len, release_at = @WINDOW@, @SPLIT@, @RELEASE@
local ios_mss, ios_limit = @IOS_MSS@, 8192
local sequence_space = 4294967296

local function get_wscale(options)
    local i = find_tcp_option(options, TCP_KIND_SCALE)
    local data = i and options[i].data
    return math.min(data and data:byte(1) or 0, 14)
end

local function ack_window(shift)
    local unit = 2 ^ shift
    return math.max(math.floor(win / unit + 0.5), math.floor(len / unit) + 1)
end

local function is_ios_syn(tcp)
    if tcp.th_win ~= 65535 or not tcp.options then return false end
    local o, n = tcp.options, #tcp.options
    if n == 8 and o[8].kind == 0 then n = 7 end
    return n == 7 and o[1].kind == 2 and o[2].kind == 1 and o[3].kind == 3 and
        o[4].kind == 1 and o[5].kind == 1 and o[6].kind == 8 and o[7].kind == 4
end

local function ios_client_data(ctx, state, tcp, payload)
    local offset = (tcp.th_seq - state.ack0) % sequence_space
    if state.hello_end then
        if state.ios_reply and offset >= state.hello_end and offset < sequence_space / 2 then
            instance_cutoff(ctx, nil)
        end
    elseif offset < 6 then
        -- Собираем первые шесть байт даже при разбитом заголовке TLS.
        local h = state.hello_header or {}
        state.hello_header = h
        for i = 1, math.min(#payload, 6 - offset) do h[offset + i] = payload:byte(i) end
        if h[1] and h[2] and h[3] and h[4] and h[5] and h[6] then
            local size = h[4] * 256 + h[5]
            if h[1] == 22 and h[2] == 3 and h[6] == 1 and size >= 4 and size <= 16384 then
                state.hello_end = 5 + size
            else
                instance_cutoff(ctx, nil)
            end
        end
    end
    return VERDICT_PASS
end

local function ios_server_data(ctx, desync, state, tcp, payload)
    if #payload == 0 or not state.ios_server_seq then return VERDICT_PASS end
    local offset = (tcp.th_seq - state.ios_server_seq) % sequence_space
    if not state.hello_end or offset >= ios_limit then
        instance_cutoff(ctx, nil)
        return VERDICT_PASS
    end
    state.ios_reply = true
    local limit = math.min(#payload, ios_limit - offset)
    if limit <= ios_mss then return VERDICT_PASS end
    -- Инъекции получают штатную метку nfqws2 и проходят мимо очереди.
    for off = 0, limit - 1, ios_mss do
        local piece = payload:sub(off + 1, math.min(off + ios_mss, limit))
        if not rawsend_payload_segmented(desync, piece, off) then return VERDICT_PASS end
    end
    if limit < #payload and not rawsend_payload_segmented(desync, payload:sub(limit + 1), limit) then
        return VERDICT_PASS
    end
    return VERDICT_DROP
end

function lets_resend(ctx, desync)
    local dis = desync.dis
    local tcp = dis.tcp
    local payload = dis.payload or ""
    local state = desync.track and desync.track.lua_state
    if not tcp or not state then return VERDICT_PASS end
    local flags = tcp.th_flags
    if bitand(flags, TH_FIN + TH_RST) ~= 0 then return VERDICT_PASS end
    if not desync.outgoing and bitand(flags, TH_SYN + TH_ACK) == TH_SYN then
        state.ios = ios_mss > 0 and is_ios_syn(tcp)
        return VERDICT_PASS
    end

    if desync.outgoing then
        if bitand(flags, TH_SYN + TH_ACK) == TH_SYN + TH_ACK then
            state.ack0 = tcp.th_ack
            state.broken_upto = 0
            if state.ios then
                state.ios_server_seq = (tcp.th_seq + 1) % sequence_space
                return VERDICT_PASS
            end
            state.win_ack = ack_window(get_wscale(tcp.options))
            -- На SYN+ACK масштаб объявляется, а поле окна передаётся в байтах.
            wsize_rewrite(dis, {wsize = math.min(win, tcp.th_win)})
            return VERDICT_MODIFY
        end
        if not state.ack0 or bitand(flags, TH_ACK) == 0 then return VERDICT_PASS end
        if state.ios then return ios_server_data(ctx, desync, state, tcp, payload) end
        if #payload > 0 or (tcp.th_ack - state.ack0) % sequence_space >= release_at then
            instance_cutoff(ctx, nil)
            return VERDICT_PASS
        end
        wsize_rewrite(dis, {wsize = math.min(state.win_ack, tcp.th_win)})
        return VERDICT_MODIFY
    end

    if not state.ack0 or #payload == 0 then return VERDICT_PASS end
    if state.ios then return ios_client_data(ctx, state, tcp, payload) end
    local offset = (tcp.th_seq - state.ack0) % sequence_space
    if offset >= release_at or offset < state.broken_upto then return VERDICT_PASS end
    if #payload <= len then return VERDICT_PASS end

    local first = payload:sub(1, len)
    local middle = payload:sub(len + 1, 2 * len)
    local tail = payload:sub(2 * len + 1)
    if not rawsend_payload_segmented(desync, first) then return VERDICT_PASS end
    if #tail > 0 and not rawsend_payload_segmented(desync, tail, 2 * len) then return VERDICT_PASS end
    local saved_badsum = desync.arg.badsum
    desync.arg.badsum = true
    local sent = rawsend_payload_segmented(desync, middle, len)
    desync.arg.badsum = saved_badsum
    if not sent then return VERDICT_PASS end

    state.broken_upto = offset + #payload
    return VERDICT_DROP
end
