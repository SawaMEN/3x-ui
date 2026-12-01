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
-- Common MTProto TCP handshake classifier shared by both algorithms.
local function is_ios_syn(tcp)
    if tcp.th_win ~= 65535 or not tcp.options then return false end
    local o, n = tcp.options, #tcp.options
    if n == 8 and o[8].kind == 0 then n = 7 end
    return n == 7 and o[1].kind == 2 and o[2].kind == 1 and o[3].kind == 3 and
        o[4].kind == 1 and o[5].kind == 1 and o[6].kind == 8 and o[7].kind == 4
end
