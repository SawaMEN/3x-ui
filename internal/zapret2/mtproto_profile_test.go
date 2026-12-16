package zapret2

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrepareMTProtoProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.lua")
	for _, profile := range []string{MTProtoProfileV2, MTProtoProfileV3} {
		c, err := PrepareMTProtoProfile(MTProtoProfile{Profile: profile, Ports: []int{8443, 443}}, MTProtoQueueStart, path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(c.Args, " "), "--server") ||
			!strings.Contains(strings.Join(c.Args, " "), "--filter-tcp=443,8443") ||
			!strings.Contains(c.Lua, "Copyright (c) 2026 LiafanX") {
			t.Fatalf("unexpected candidate: %v", c.Args)
		}
		if strings.Count(c.Lua, "local function is_ios_syn(") != 1 {
			t.Fatal("common TCP classifier must be included exactly once")
		}
		for _, marker := range []string{"@WINDOW@", "@IOS_MSS@", "@HOLD@", "@TOTAL@", "@CHOP@", "${", "$("} {
			if strings.Contains(c.Lua, marker) {
				t.Fatalf("unexpanded Lua marker %s", marker)
			}
		}
	}
	zero := 0
	c, err := PrepareMTProtoProfile(MTProtoProfile{Profile: MTProtoProfileV3, Ports: []int{443}, Total: &zero, Chop: &zero}, MTProtoQueueEnd, path)
	if err != nil || !strings.Contains(strings.Join(c.Args, " "), "total=0:") || !strings.Contains(strings.Join(c.Args, " "), "sh=0:") {
		t.Fatalf("explicit zero must survive defaults: %v %v", c.Args, err)
	}
	for _, p := range []MTProtoProfile{
		{Profile: "unknown", Ports: []int{443}},
		{Profile: MTProtoProfileV2, Ports: []int{443, 443}},
		{Profile: MTProtoProfileV2, Ports: []int{0}},
		{Profile: MTProtoProfileV2, Ports: []int{443}, Split: 768},
		{Profile: MTProtoProfileV3, Ports: []int{443}, Hold: 99},
		{Profile: MTProtoProfileV3, Ports: []int{443}, IOS: "exclude"},
	} {
		if _, err := PrepareMTProtoProfile(p, MTProtoQueueStart, path); err == nil {
			t.Fatalf("invalid candidate accepted: %+v", p)
		}
	}
	if _, err := PrepareMTProtoProfile(MTProtoProfile{Profile: MTProtoProfileV2, Ports: []int{443}}, 2400, path); err == nil {
		t.Fatal("MTProto candidate may not use outbound queue")
	}
}

func TestNewMTProtoCandidates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.lua")
	for _, tc := range []struct {
		profile, handler, marker string
	}{
		{MTProtoProfileV31, "--lua-desync=paws:", "Copyright (c) 2026 LiafanX"},
		{MTProtoProfileV6, "--lua-desync=meko_v6:", "2026 MEKO"},
	} {
		c, err := PrepareMTProtoProfile(MTProtoProfile{Profile: tc.profile, Ports: []int{443}}, MTProtoQueueStart, path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(c.Args, " "), tc.handler) || !strings.Contains(c.Lua, tc.marker) || strings.Contains(c.Lua, "${") {
			t.Fatalf("invalid candidate for %s", tc.profile)
		}
	}
}

func TestOfficialNfqws2MTProtoCandidates(t *testing.T) {
	if os.Getenv("ZAPRET2_UPSTREAM_SMOKE") != "1" {
		t.Skip("requires official nfqws2")
	}
	for _, profile := range []string{MTProtoProfileV2, MTProtoProfileV3, MTProtoProfileV31, MTProtoProfileV6} {
		t.Run(profile, func(t *testing.T) {
			stage, err := newMTProtoStage(Directory())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(stage) })
			path, err := filepath.Abs(filepath.Join(stage, "profile.lua"))
			if err != nil {
				t.Fatal(err)
			}
			c, err := PrepareMTProtoProfile(MTProtoProfile{Profile: profile, Ports: []int{8443}}, MTProtoQueueStart, path)
			if err != nil {
				t.Fatal(err)
			}
			if err := writeMTProtoLua(path, c.Lua); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, BinaryPath(), append([]string{"--dry-run"}, c.Args...)...)
			cmd.Dir = Directory()
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("official nfqws2 rejected MTProto %s: %v: %s", profile, err, out)
			}
		})
	}
}
