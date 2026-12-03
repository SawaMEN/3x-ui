package zapret2

import (
	"path/filepath"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// Exercise the actual generated Lua with deterministic packet I/O stubs.
// The official nfqws2 smoke test separately validates the real runtime API.
func TestMTProtoV3Reliability(t *testing.T) {
	c, err := PrepareMTProtoProfile(MTProtoProfile{Profile: MTProtoProfileV3, Ports: []int{443}}, MTProtoQueueStart, filepath.Join(t.TempDir(), "profile.lua"))
	if err != nil {
		t.Fatal(err)
	}
	const mocks = `
TH_FIN, TH_SYN, TH_RST, TH_ACK = 1, 2, 4, 16
TCP_KIND_TS = 8
VERDICT_PASS, VERDICT_DROP, VERDICT_MODIFY = 0, 1, 2
function bitand(a, b)
    local result, bit = 0, 1
    while a > 0 and b > 0 do
        if a % 2 == 1 and b % 2 == 1 then result = result + bit end
        a = (a - a % 2) / 2
        b = (b - b % 2) / 2
        bit = bit * 2
    end
    return result
end
function deepcopy(v)
    if type(v) ~= "table" then return v end
    local copy = {}
    for k, item in pairs(v) do copy[k] = deepcopy(item) end
    return copy
end
function DLOG() end
function find_tcp_option(opts, kind)
    for i, opt in ipairs(opts) do if opt.kind == kind then return i end end
end
sent, fail_at = {}, 0
function rawsend_payload_segmented(d, payload, off)
    sent[#sent + 1] = {payload = payload, seq = d.dis.tcp.th_seq, off = off}
    return #sent ~= fail_at
end
function packet(state, outgoing, payload, seq, ack, flags, options)
    return {
        arg = {hold = 500, sh = 92, total = 4096},
        outgoing = outgoing,
        track = {lua_state = state},
        dis = {payload = payload, tcp = {
            th_seq = seq, th_ack = ack, th_flags = flags or TH_ACK,
            options = options, th_win = 1024
        }}
    }
end
`
	for _, tc := range []struct {
		name, script string
	}{
		{"oversized initial packet", `
local state = {paws_ok = true, paws_client0 = 100}
assert(paws(nil, packet(state, false, string.rep("a", 9000), 100, 0)) == VERDICT_PASS)
assert(not state.paws_hold and #sent == 0)
`},
		{"head send failure", `
local state = {paws_ok = true, paws_client0 = 100}
fail_at = 1
assert(paws(nil, packet(state, false, string.rep("a", 600), 100, 0)) == VERDICT_PASS)
assert(not state.paws_hold and not state.paws_pending)
`},
		{"sequence wrap and overflow", `
local state = {paws_ok = true, paws_client0 = 4294967200}
assert(paws(nil, packet(state, false, string.rep("a", 600), 4294967200, 0)) == VERDICT_DROP)
assert(state.paws_pending[1].dis.tcp.th_seq == 404)
assert(state.paws_bytes == 100)
assert(paws(nil, packet(state, false, string.rep("b", 8192), 504, 0)) == VERDICT_PASS)
assert(state.paws_ready and state.paws_pending == nil and state.paws_bytes == 0)
assert(#sent == 2 and #sent[2].payload == 100)
`},
		{"response send failure", `
local state = {paws_ok = true, paws_ready = true, paws_sisn = 100}
fail_at = 2
assert(paws(nil, packet(state, true, string.rep("a", 200), 101, 0)) == VERDICT_PASS)
assert(#sent == 2)
`},
		{"response success", `
local state = {paws_ok = true, paws_ready = true, paws_sisn = 100}
assert(paws(nil, packet(state, true, string.rep("a", 200), 101, 0)) == VERDICT_DROP)
assert(#sent == 3)
`},
		{"missing timestamps", `
local state = {}
assert(paws(nil, packet(state, true, "", 100, 200, TH_SYN + TH_ACK)) == VERDICT_MODIFY)
assert(state.paws_effmode == "badseq")
`},
		{"invalid timestamp data", `
local state = {paws_ok = true, paws_client0 = 100, paws_effmode = "ts"}
assert(paws(nil, packet(state, true, "", 100, 600, TH_ACK, {{kind = TCP_KIND_TS, data = "x"}})) == VERDICT_PASS)
assert(#sent == 0 and state.paws_ready)
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			L := lua.NewState()
			defer L.Close()
			if err := L.DoString(mocks + "\n" + c.Lua + "\n" + tc.script); err != nil {
				t.Fatal(err)
			}
		})
	}
}
