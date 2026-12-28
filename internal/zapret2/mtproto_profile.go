package zapret2

// MTProto server-side profiles are separate from the outbound SOCKS profiles.
// Candidate preparation is pure; the existing MEKO runtime commits the
// validated profiles and their firewall rules separately.
import (
	_ "embed"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

//go:embed mtproto_profiles/common.lua
var mtprotoCommonLua string

//go:embed mtproto_profiles/v2.lua
var mtprotoV2Lua string

//go:embed mtproto_profiles/v3.lua
var mtprotoV3Lua string

//go:embed mtproto_profiles/v31.lua
var mtprotoV31Lua string

//go:embed mtproto_profiles/v6.lua
var mtprotoV6Lua string

const (
	MTProtoProfileV2  = "zapret2-v2"
	MTProtoProfileV3  = "zapret2-v3"
	MTProtoProfileV31 = "zapret2-v3.1"
	MTProtoProfileV6  = "zapret2-v6"
	// 2400..2431 are reserved by the existing outbound runtime.
	MTProtoQueueStart = 2500
	MTProtoQueueEnd   = 2563
)

type MTProtoProfile struct {
	Profile string `json:"profile"`
	Ports   []int  `json:"ports"`
	IOS     string `json:"ios,omitempty"`
	Window  int    `json:"window,omitempty"`
	Split   int    `json:"split,omitempty"`
	Release int    `json:"release,omitempty"`
	IOSMSS  int    `json:"iosMss,omitempty"`
	Hold    int    `json:"hold,omitempty"`
	Total   *int   `json:"total,omitempty"`
	Chop    *int   `json:"chop,omitempty"`
}

type MTProtoCandidate struct {
	Profile MTProtoProfile
	Lua     string
	Args    []string
}

func intDefault(n, fallback int) int {
	if n == 0 {
		return fallback
	}
	return n
}

func optionalInt(n *int, fallback int) int {
	if n == nil {
		return fallback
	}
	return *n
}

// PrepareMTProtoProfile validates all numeric values and builds a candidate
// for nfqws2 --dry-run. The caller must stage the returned Lua at luaPath.
// No shell evaluation is involved; profile and queue cannot overlap egress.
func PrepareMTProtoProfile(p MTProtoProfile, queue int, luaPath string) (MTProtoCandidate, error) {
	if queue < MTProtoQueueStart || queue > MTProtoQueueEnd {
		return MTProtoCandidate{}, fmt.Errorf("MTProto NFQUEUE must be %d..%d", MTProtoQueueStart, MTProtoQueueEnd)
	}
	if len(p.Ports) == 0 || len(p.Ports) > 32 {
		return MTProtoCandidate{}, fmt.Errorf("MTProto profile requires 1..32 ports")
	}
	if !filepath.IsAbs(luaPath) || strings.ContainsAny(luaPath, "\x00\r\n") {
		return MTProtoCandidate{}, fmt.Errorf("invalid MTProto Lua path")
	}
	p.Ports = append([]int(nil), p.Ports...)
	sort.Ints(p.Ports)
	portStrings := make([]string, len(p.Ports))
	for i, port := range p.Ports {
		if port < 1 || port > 65535 || i > 0 && p.Ports[i-1] == port {
			return MTProtoCandidate{}, fmt.Errorf("invalid or duplicate MTProto TCP port %d", port)
		}
		portStrings[i] = strconv.Itoa(port)
	}
	if p.IOS == "" {
		p.IOS = "split"
	}
	if p.IOS != "split" && p.IOS != "normal" {
		return MTProtoCandidate{}, fmt.Errorf("unsupported iOS mode %q; exclusion requires a separate nftables policy", p.IOS)
	}
	root, err := filepath.Abs(Directory())
	if err != nil {
		return MTProtoCandidate{}, err
	}
	args := []string{
		fmt.Sprintf("--qnum=%d", queue),
		"--server",
		"--lua-init=@" + filepath.Join(root, "lua", "zapret-lib.lua"),
		"--lua-init=@" + filepath.Join(root, "lua", "zapret-antidpi.lua"),
		"--lua-init=@" + luaPath,
		"--filter-tcp=" + strings.Join(portStrings, ","),
		"--out-range=a", "--in-range=a", "--payload-disable=all",
	}
	var lua string
	switch p.Profile {
	case MTProtoProfileV2:
		p.Window = intDefault(p.Window, 768)
		p.Split = intDefault(p.Split, 256)
		p.Release = intDefault(p.Release, 1400)
		p.IOSMSS = intDefault(p.IOSMSS, 92)
		if p.Window < 2 || p.Window > 1400 || p.Split < 1 || p.Split >= p.Window ||
			p.Release < 1 || p.Release > 65535 || p.IOSMSS < 64 || p.IOSMSS > 1460 {
			return MTProtoCandidate{}, fmt.Errorf("invalid MTProto v2 window, split, release or iOS MSS")
		}
		mss := p.IOSMSS
		if p.IOS == "normal" {
			mss = 0
		}
		lua = strings.NewReplacer("@WINDOW@", strconv.Itoa(p.Window), "@SPLIT@", strconv.Itoa(p.Split),
			"@RELEASE@", strconv.Itoa(p.Release), "@IOS_MSS@", strconv.Itoa(mss)).Replace(mtprotoV2Lua)
		args = append(args, "--lua-desync=lets_resend")
	case MTProtoProfileV3:
		p.Hold = intDefault(p.Hold, 500)
		total, chop := optionalInt(p.Total, 55296), optionalInt(p.Chop, 92)
		if p.Hold < 100 || p.Hold > 4000 || total < 0 || total > 200000 || total > 0 && total < 4096 ||
			chop < 0 || chop > 1460 || chop > 0 && chop < 32 {
			return MTProtoCandidate{}, fmt.Errorf("invalid MTProto v3 hold, total or response fragment")
		}
		p.Total, p.Chop = &total, &chop
		lua = strings.NewReplacer("@HOLD@", strconv.Itoa(p.Hold), "@TOTAL@", strconv.Itoa(total),
			"@CHOP@", strconv.Itoa(chop)).Replace(mtprotoV3Lua)
		ios := p.IOS
		if ios == "normal" {
			ios = "all"
		}
		args = append(args, fmt.Sprintf("--lua-desync=paws:mode=ts:hold=%d:total=%d:seg=1300:tsback=120000:seqoff=1073741824:sh=%d:shlimit=8192:ios=%s", p.Hold, total, chop, ios))
	case MTProtoProfileV31:
		lua = mtprotoV31Lua
		// Use the original local-listener defaults, without bridge/global tuning.
		args = append(args, "--lua-desync=paws:mode=ts:iosmode=ts:nots=badack:fake=ssh:hold=500:shortch=0:holdwin=500:total=3584:seg=1280:tsback=120000:seqoff=1073741824:sh=0:shlimit=2048:ios=all:fb=0:other_fragment=off")
	case MTProtoProfileV6:
		lua = mtprotoV6Lua
		args = append(args, "--lua-desync=meko_v6:mode=seq0:win=32")
	default:
		return MTProtoCandidate{}, fmt.Errorf("unknown MTProto profile %q", p.Profile)
	}
	args = append(args, "--new")
	if p.Profile == MTProtoProfileV2 || p.Profile == MTProtoProfileV3 {
		lua = mtprotoCommonLua + "\n" + lua
	}
	return MTProtoCandidate{Profile: p, Lua: lua, Args: args}, nil
}
