package externalvpn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const trustTunnelOwnerChain = "xui_trusttunnel_owner_v1"

type trustTunnelNFTCommand func(context.Context, string, ...string) ([]byte, error)

// Serialize transactions in the panel. The dedicated table is reserved to
// this controller; concurrent external mutation of that table is unsupported.
var trustTunnelNFTMu sync.Mutex

type trustTunnelNFT struct {
	command trustTunnelNFTCommand
}

func newTrustTunnelNFT() trustTunnelNFT {
	return trustTunnelNFT{command: func(ctx context.Context, input string, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "nft", args...)
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("nft %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return out, nil
	}}
}

type trustTunnelNFTState struct {
	present   bool
	owned     bool
	complete  bool
	canonical []byte
}

type trustTunnelNFTLease struct {
	table     string
	family    string
	canonical []byte
}

// Inspect via JSON instead of treating every failed list as "not found".
// Ignore kernel-assigned handles but retain every rule expression and chain
// attribute. A lease can then detect changes even if the rule count matches.
func (n trustTunnelNFT) inspect(ctx context.Context, table string) (trustTunnelNFTState, error) {
	return n.inspectFamily(ctx, "ip", table)
}

func (n trustTunnelNFT) inspectFamily(ctx context.Context, family, table string) (trustTunnelNFTState, error) {
	var state trustTunnelNFTState
	raw, err := n.command(ctx, "", "-j", "list", "tables")
	if err != nil {
		return state, err
	}
	var listing struct {
		Nftables []struct {
			Table *struct{ Family, Name string }
		}
	}
	if err := json.Unmarshal(raw, &listing); err != nil || listing.Nftables == nil {
		return state, fmt.Errorf("invalid nft table listing: %w", err)
	}
	for _, entry := range listing.Nftables {
		if entry.Table != nil && entry.Table.Family == family && entry.Table.Name == table {
			state.present = true
		}
	}
	if !state.present {
		return state, nil
	}
	raw, err = n.command(ctx, "", "-j", "-s", "list", "table", family, table)
	if err != nil {
		return state, err
	}
	var doc struct{ Nftables []map[string]json.RawMessage }
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Nftables == nil {
		return state, fmt.Errorf("invalid nft table state: %w", err)
	}
	chains := map[string]int{}
	rules := map[string]int{}
	var canonical []map[string]any
	tables := 0
	unknown := false
	for _, entry := range doc.Nftables {
		for kind, body := range entry {
			if kind == "metainfo" {
				continue
			}
			var obj map[string]any
			if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
				return state, fmt.Errorf("invalid nft object %s: %w", kind, err)
			}
			delete(obj, "handle")
			canonical = append(canonical, map[string]any{kind: obj})
			switch kind {
			case "table":
				if obj["family"] != family || obj["name"] != table {
					return state, errors.New("unexpected nft table identity")
				}
				tables++
			case "chain":
				if obj["family"] != family || obj["table"] != table {
					return state, errors.New("unexpected nft chain identity")
				}
				name, _ := obj["name"].(string)
				chains[name]++
				if name == trustTunnelOwnerChain && obj["hook"] == nil {
					state.owned = true
				}
			case "rule":
				if obj["family"] != family || obj["table"] != table {
					return state, errors.New("unexpected nft rule identity")
				}
				name, _ := obj["chain"].(string)
				rules[name]++
				if expr, ok := obj["expr"].([]any); !ok || len(expr) == 0 {
					unknown = true
				}
			default:
				unknown = true
			}
		}
	}
	state.complete = state.owned && !unknown && tables == 1 && len(chains) == 3 &&
		chains[trustTunnelOwnerChain] == 1 && chains["redirect_udp"] == 1 &&
		chains["guard_internal"] == 1 && len(rules) == 2 &&
		rules["redirect_udp"] == 1 && rules["guard_internal"] == 3
	state.canonical, err = json.Marshal(canonical)
	return state, err
}

func (n trustTunnelNFT) batch(ctx context.Context, rules string) error {
	if _, err := n.command(ctx, rules, "-c", "-f", "-"); err != nil {
		return err
	}
	_, err := n.command(ctx, rules, "-f", "-")
	return err
}

// apply installs redirect and guard atomically. Existing foreign tables are
// never replaced. Preserve an owned table if syntax or application fails;
// restore its exact prior rules if the post-commit inspection fails.
// Call before starting the wildcard endpoint; the caller owns port reservation.
func (n trustTunnelNFT) apply(ctx context.Context, inst Instance) (trustTunnelNFTLease, error) {
	trustTunnelNFTMu.Lock()
	defer trustTunnelNFTMu.Unlock()
	plan, err := planTrustTunnelRedirect(inst)
	if err != nil {
		return trustTunnelNFTLease{}, err
	}
	rules, err := renderTrustTunnelRedirectRules(inst)
	if err != nil {
		return trustTunnelNFTLease{}, err
	}
	old, err := n.inspectFamily(ctx, plan.Family, plan.Table)
	if err != nil {
		return trustTunnelNFTLease{}, err
	}
	deleteTable := "delete table " + plan.Family + " " + plan.Table + "\n"
	var snapshot []byte
	if old.present {
		if !old.owned {
			return trustTunnelNFTLease{}, errors.New("refusing to replace foreign nftables table " + plan.Table)
		}
		snapshot, err = n.command(ctx, "", "-s", "list", "table", plan.Family, plan.Table)
		if err != nil {
			return trustTunnelNFTLease{}, err
		}
		rules = deleteTable + rules
	}
	if err := n.batch(ctx, rules); err != nil {
		return trustTunnelNFTLease{}, err
	}
	state, err := n.inspectFamily(ctx, plan.Family, plan.Table)
	if err == nil && state.complete {
		return trustTunnelNFTLease{table: plan.Table, family: plan.Family, canonical: state.canonical}, nil
	}
	if err == nil {
		err = errors.New("incomplete TrustTunnel redirect after nft transaction")
	}
	// The initial transaction committed. Inspect again with an independent
	// bounded context, because caller cancellation must not prevent recovery.
	// Never delete a table if its ownership cannot be established.
	recovery, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	current, inspectErr := n.inspectFamily(recovery, plan.Family, plan.Table)
	if inspectErr != nil {
		return trustTunnelNFTLease{}, errors.Join(err, fmt.Errorf("cannot safely inspect for rollback: %w", inspectErr))
	}
	if current.present && !current.owned {
		return trustTunnelNFTLease{}, errors.Join(err, errors.New("rollback refused: table ownership changed"))
	}
	restore := ""
	if current.present {
		restore = deleteTable
	}
	if old.present {
		restore += string(snapshot) + "\n"
	}
	if restore != "" {
		if restoreErr := n.batch(recovery, restore); restoreErr != nil {
			return trustTunnelNFTLease{}, errors.Join(err, fmt.Errorf("nft rollback failed: %w", restoreErr))
		}
	}
	return trustTunnelNFTLease{}, err
}

func (n trustTunnelNFT) check(ctx context.Context, lease trustTunnelNFTLease) error {
	trustTunnelNFTMu.Lock()
	defer trustTunnelNFTMu.Unlock()
	family := lease.family
	if family == "" {
		family = "ip"
	}
	state, err := n.inspectFamily(ctx, family, lease.table)
	if err != nil {
		return err
	}
	if !state.complete || !bytes.Equal(state.canonical, lease.canonical) {
		return errors.New("TrustTunnel redirect or port guard changed")
	}
	return nil
}

// removeStopped is deliberately separate from check/apply: removing a guard
// while an endpoint still owns a wildcard socket would expose its internal
// port. The lifecycle supervisor must stop and reap it before calling this.
func (n trustTunnelNFT) removeStopped(ctx context.Context, inst Instance) error {
	trustTunnelNFTMu.Lock()
	defer trustTunnelNFTMu.Unlock()
	plan, err := planTrustTunnelRedirect(inst)
	if err != nil {
		return err
	}
	state, err := n.inspectFamily(ctx, plan.Family, plan.Table)
	if err != nil || !state.present {
		return err
	}
	if !state.owned {
		return errors.New("refusing to remove foreign nftables table " + plan.Table)
	}
	return n.batch(ctx, "delete table "+plan.Family+" "+plan.Table+"\n")
}
