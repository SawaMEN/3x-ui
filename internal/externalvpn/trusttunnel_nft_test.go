package externalvpn

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

const ttTables = `{"nftables":[{"table":{"family":"ip","name":"xui_tt_42"}}]}`
const ttEmpty = `{"nftables":[]}`
const ttForeign = `{"nftables":[{"table":{"family":"ip","name":"xui_tt_42"}},{"chain":{"family":"ip","table":"xui_tt_42","name":"foreign"}}]}`
const ttOwned = `{"nftables":[{"table":{"family":"ip","name":"xui_tt_42"}},{"chain":{"family":"ip","table":"xui_tt_42","name":"xui_trusttunnel_owner_v1"}},{"chain":{"family":"ip","table":"xui_tt_42","name":"redirect_udp"}},{"chain":{"family":"ip","table":"xui_tt_42","name":"guard_internal"}},{"rule":{"family":"ip","table":"xui_tt_42","chain":"redirect_udp","expr":[{"redirect":{}}]}},{"rule":{"family":"ip","table":"xui_tt_42","chain":"guard_internal","expr":[{"drop":null}]}},{"rule":{"family":"ip","table":"xui_tt_42","chain":"guard_internal","expr":[{"return":null}]}},{"rule":{"family":"ip","table":"xui_tt_42","chain":"guard_internal","expr":[{"drop":null}]}}]}`

func TestTrustTunnelNFTRefusesForeignTable(t *testing.T) {
	n := trustTunnelNFT{command: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "-j list tables":
			return []byte(ttTables), nil
		case "-j -s list table ip xui_tt_42":
			return []byte(ttForeign), nil
		default:
			t.Fatal("foreign table mutation attempted", args)
			return nil, nil
		}
	}}
	if _, err := n.apply(context.Background(), redirectFixture()); err == nil {
		t.Fatal("foreign table replaced")
	}
	if err := n.removeStopped(context.Background(), redirectFixture()); err == nil {
		t.Fatal("foreign table removed")
	}
}

func TestTrustTunnelNFTAtomicCheckFailure(t *testing.T) {
	n := trustTunnelNFT{command: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "-j list tables":
			return []byte(ttTables), nil
		case "-j -s list table ip xui_tt_42":
			return []byte(ttOwned), nil
		case "-s list table ip xui_tt_42":
			return []byte("table ip xui_tt_42 {}"), nil
		case "-c -f -":
			return nil, errors.New("syntax check rejected")
		default:
			t.Fatal("mutation after failed preflight", args)
			return nil, nil
		}
	}}
	if _, err := n.apply(context.Background(), redirectFixture()); err == nil {
		t.Fatal("preflight failure hidden")
	}
}

func TestTrustTunnelNFTCheckDetectsRuleChange(t *testing.T) {
	raw := ttOwned
	n := trustTunnelNFT{command: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if strings.Join(args, " ") == "-j list tables" {
			return []byte(ttTables), nil
		}
		return []byte(raw), nil
	}}
	state, err := n.inspect(context.Background(), "xui_tt_42")
	if err != nil || !state.complete {
		t.Fatal(state, err)
	}
	lease := trustTunnelNFTLease{table:"xui_tt_42", canonical:state.canonical}
	if err := n.check(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	raw = strings.Replace(raw, "drop", "accept", 1)
	if err := n.check(context.Background(), lease); err == nil {
		t.Fatal("changed guard not detected")
	}
}

// Executed only by the disposable namespace smoke test, never on a host
// firewall by the ordinary Go suite.
func TestTrustTunnelNFTNamespace(t *testing.T) {
	action := os.Getenv("XUI_TEST_TRUSTTUNNEL_NFT")
	if action == "" {
		t.Skip("namespace smoke test only")
	}
	inst := redirectFixture()
	inst.TrustTunnelQUICBind = trustTunnelNamespaceBind()
	inst.Settings.TrustTunnelQUICBind = inst.TrustTunnelQUICBind
	n := newTrustTunnelNFT()
	ctx := context.Background()
	switch action {
	case "apply":
		lease, err := n.apply(ctx, inst)
		if err != nil {
			t.Fatal(err)
		}
		if err := n.check(ctx, lease); err != nil {
			t.Fatal(err)
		}
		// Reconcile an existing owned table atomically.
		lease, err = n.apply(ctx, inst)
		if err != nil {
			t.Fatal(err)
		}
		if err := n.check(ctx, lease); err != nil {
			t.Fatal(err)
		}
	case "remove":
		for i:=0; i<2; i++ {
			if err := n.removeStopped(ctx, inst); err != nil {
				t.Fatal(err)
			}
		}
		plan, err := planTrustTunnelRedirect(inst)
		if err != nil { t.Fatal(err) }
		state, err := n.inspectFamily(ctx, plan.Family, plan.Table)
		if err != nil || state.present {
			t.Fatal("owned table remains", err)
		}
	default:
		t.Fatal("unknown namespace test action")
	}
}
