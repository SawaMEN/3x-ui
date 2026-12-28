package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"gorm.io/gorm"

	"github.com/SawaMEN/3x-ui/v3/internal/crypto/nodetoken"
	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/logger"
)

type ManagerRelayInput struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Address    string `json:"address"`
	SSHPort    int    `json:"sshPort"`
	Username   string `json:"username"`
	HostKey    string `json:"hostKey"`
	Credential string `json:"credential"`
	KeyAuth    bool   `json:"keyAuth"`
	NodeID     int    `json:"nodeId"`
}

func (s *ManagerService) SaveRelay(owner int, in ManagerRelayInput) (*model.ManagerRelay, error) {
	managerMu.Lock()
	defer managerMu.Unlock()
	db := database.GetDB()
	if in.Name == "" || len(in.Name) > 256 || in.SSHPort < 1 || in.SSHPort > 65535 || in.Username == "" || len(in.Credential) > 65536 {
		return nil, fmt.Errorf("invalid relay settings")
	}
	if net.ParseIP(in.Address) == nil {
		if _, err := managerDomain(in.Address); err != nil {
			return nil, err
		}
	}
	if !strings.HasPrefix(in.HostKey, "SHA256:") || len(in.HostKey) != 50 {
		return nil, fmt.Errorf("provide the SSH SHA256 host key fingerprint from the server console")
	}
	var node model.Node
	if err := db.First(&node, in.NodeID).Error; err != nil {
		return nil, err
	}
	r := model.ManagerRelay{UserID: owner, Name: in.Name, Address: in.Address, SSHPort: in.SSHPort, Username: in.Username, HostKey: in.HostKey, KeyAuth: in.KeyAuth, NodeID: in.NodeID}
	err := db.Transaction(func(tx *gorm.DB) error {
		if in.ID > 0 {
			if err := tx.Where("id = ? AND user_id = ?", in.ID, owner).First(&r).Error; err != nil {
				return err
			}
			if r.Installed {
				return fmt.Errorf("uninstall relay before editing")
			}
			var n int64
			if err := tx.Model(&model.ManagerOperation{}).Where("relay_id = ? AND state IN ?", in.ID, []string{"queued", "running"}).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return fmt.Errorf("relay has a pending operation")
			}
			r.Name, r.Address, r.SSHPort, r.Username, r.HostKey, r.NodeID = in.Name, in.Address, in.SSHPort, in.Username, in.HostKey, in.NodeID
			if in.Credential != "" {
				r.KeyAuth = in.KeyAuth
			}
		} else {
			if in.Credential == "" {
				return fmt.Errorf("SSH credential is required")
			}
			if err := tx.Create(&r).Error; err != nil {
				return err
			}
		}
		if in.Credential != "" {
			enc, err := nodetoken.Encrypt(-r.ID, in.Credential)
			if err != nil {
				return err
			}
			r.Credential = enc
		}
		return tx.Save(&r).Error
	})

	return &r, err
}

func (s *ManagerService) EnqueueRelay(owner, id int, kind string) (*model.ManagerOperation, error) {
	managerMu.Lock()
	defer managerMu.Unlock()
	if kind != "relay-install" && kind != "relay-uninstall" && kind != "relay-delete" && kind != "relay-health" {
		return nil, fmt.Errorf("invalid operation")
	}
	db := database.GetDB()
	var r model.ManagerRelay
	if err := db.Where("id = ? AND user_id = ?", id, owner).First(&r).Error; err != nil {
		return nil, err
	}
	if kind == "relay-health" && !r.Installed {
		return nil, fmt.Errorf("relay is not installed")
	}
	key := fmt.Sprintf("relay/%d", id)
	var old model.ManagerOperation
	if err := db.Where("active_key = ?", key).First(&old).Error; err == nil {
		// A manual action takes precedence over a queued background check.
		if old.Kind != "relay-health" || kind == "relay-health" {
			return &old, nil
		}
		if old.State != "queued" {
			return nil, fmt.Errorf("relay health check is running; retry after it completes")
		}
		if err := db.Delete(&old).Error; err != nil {
			return nil, err
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	op := &model.ManagerOperation{UserID: owner, RelayID: id, Kind: kind, State: "queued", ActiveKey: &key, Total: 1}
	return op, db.Create(op).Error
}

func (s *ManagerService) executeRelay(ctx context.Context, op *model.ManagerOperation) error {
	db := database.GetDB()
	var r model.ManagerRelay
	if err := db.Where("id = ? AND user_id = ?", op.RelayID, op.UserID).First(&r).Error; err != nil {
		return err
	}
	if op.Kind == "relay-health" {
		if !r.Installed {
			op.Completed = 1
			op.Message = "Relay is not installed"
			return nil
		}
		ip, ports, err := managerRelayDesired(ctx, r, nil)
		if err != nil {
			return err
		}
		script, err := managerRelayHealthScript(r.ID, managerRelayFingerprint(ip, ports))
		if err != nil {
			return err
		}
		if err := managerSSH(ctx, r, script); err != nil {
			var status *ssh.ExitError
			if !errors.As(err, &status) || status.ExitStatus() != 42 {
				return err // Transport or inspection failure is not proof of drift.
			}
			// Use the exact same desired snapshot as the check.
			apply, err := managerRelayScript(r.ID, ip, ports, true)
			if err != nil {
				return err
			}
			if err := managerSSH(ctx, r, apply); err != nil {
				return fmt.Errorf("relay recovery: %w", err)
			}
			op.Message = "Relay configuration restored"
		} else {
			op.Message = "Relay rules healthy"
		}
		op.Completed = 1
		return nil
	}
	install := op.Kind == "relay-install"
	if !install {
		var subs []model.ManagerSubscription
		if err := db.Where("user_id = ?", op.UserID).Find(&subs).Error; err != nil {
			return err
		}
		for _, sub := range subs {
			entries := append(slices.Clone(sub.Entries), sub.Published...)
			for _, g := range sub.Retired {
				if g.ExpiresAt > time.Now().UnixMilli() {
					entries = append(entries, g.Entries...)
				}
			}
			for _, e := range entries {
				if e.RelayID == r.ID {
					return fmt.Errorf("remove relay from subscriptions and regenerate before uninstalling")
				}
			}
		}
	}
	if op.Kind == "relay-delete" && !r.Installed {
		var n int64
		if err := db.Model(&model.ManagerOperation{}).Where("relay_id = ? AND kind = ? AND state IN ?", r.ID, "relay-install", []string{"failed", "interrupted"}).Count(&n).Error; err != nil {
			return err
		}
		if n == 0 {
			return db.Delete(&r).Error
		}
	}
	if err := managerRetry(ctx, op, func() error { return s.applyRelay(ctx, r, install, nil) }); err != nil {
		return err
	}
	r.Installed = install
	if err := db.Save(&r).Error; err != nil {
		return err
	}
	op.Completed = 1
	if op.Kind == "relay-delete" {
		return db.Delete(&r).Error
	}
	return nil
}

func (s *ManagerService) updateRelayPorts(ctx context.Context, entries []model.ManagerEntry) error {
	ids := map[int]bool{}
	for _, e := range entries {
		if e.RelayID > 0 {
			ids[e.RelayID] = true
		}
	}
	for id := range ids {
		var r model.ManagerRelay
		if err := database.GetDB().First(&r, id).Error; err != nil {
			return err
		}
		if !r.Installed {
			return fmt.Errorf("relay is not installed")
		}
		if err := s.applyRelay(ctx, r, true, entries); err != nil {
			return err
		}
	}
	return nil
}

func (s *ManagerService) applyRelay(ctx context.Context, r model.ManagerRelay, install bool, staging []model.ManagerEntry, excluded ...int) error {
	ip, ports, err := managerRelayDesired(ctx, r, staging, excluded...)
	if err != nil {
		return err
	}
	script, err := managerRelayScript(r.ID, ip, ports, install)
	if err != nil {
		return err
	}
	return managerSSH(ctx, r, script)
}

func managerRelayDesired(ctx context.Context, r model.ManagerRelay, staging []model.ManagerEntry, excluded ...int) (netip.Addr, []int, error) {
	db := database.GetDB()
	var node model.Node
	if err := db.First(&node, r.NodeID).Error; err != nil {
		return netip.Addr{}, nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", node.Address)
	if err != nil {
		return netip.Addr{}, nil, err
	}
	if len(ips) == 0 {
		return netip.Addr{}, nil, fmt.Errorf("node has no IP")
	}
	ip := ips[0].Unmap()
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsPrivate() && !node.AllowPrivateAddress {
		return netip.Addr{}, nil, fmt.Errorf("node destination is not allowed")
	}
	entries := slices.Clone(staging)
	var subs []model.ManagerSubscription
	if err := db.Where("user_id = ?", r.UserID).Find(&subs).Error; err != nil {
		return netip.Addr{}, nil, err
	}
	for _, sub := range subs {
		if slices.Contains(excluded, sub.ID) {
			continue
		}
		entries = append(entries, sub.Published...)
		for _, g := range sub.Retired {
			if g.ExpiresAt > time.Now().UnixMilli() {
				entries = append(entries, g.Entries...)
			}
		}
	}
	ports := []int{}
	for _, e := range entries {
		if e.RelayID == r.ID && e.ActiveInboundID > 0 {
			var ib model.Inbound
			if err := db.Where("user_id = ?", r.UserID).First(&ib, e.ActiveInboundID).Error; err != nil {
				return netip.Addr{}, nil, err
			}
			ports = append(ports, ib.Port)
		}
	}
	slices.Sort(ports)
	ports = slices.Compact(ports)
	return ip, ports, nil
}

func managerRelayFingerprint(ip netip.Addr, ports []int) string {
	ports = slices.Clone(ports)
	slices.Sort(ports)
	ports = slices.Compact(ports)
	h := sha256.New()
	fmt.Fprintf(h, "relay-v2:%s", ip.Unmap())
	for _, port := range ports {
		fmt.Fprintf(h, ":%d", port)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func managerRelayScript(id int, ip netip.Addr, ports []int, install bool) (string, error) {
	if id < 1 || !ip.IsValid() || ip.Zone() != "" || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return "", fmt.Errorf("invalid relay destination")
	}
	ports = slices.Clone(ports)
	slices.Sort(ports)
	ports = slices.Compact(ports)
	for _, port := range ports {
		if port < 1 || port > 65535 {
			return "", fmt.Errorf("invalid port")
		}
	}
	cmd, sysctl := "iptables", "net.ipv4.ip_forward=1"
	if ip.Is6() {
		cmd, sysctl = "ip6tables", "net.ipv6.conf.all.forwarding=1"
	}
	chain := fmt.Sprintf("XMGR_%d", id)
	path := fmt.Sprintf("/etc/3x-ui-manager/relay-%d.sh", id)
	unit := fmt.Sprintf("3x-ui-manager-relay-%d.service", id)
	hooks := []struct{ table, hook, chain string }{{"nat", "PREROUTING", chain + "D"}, {"nat", "POSTROUTING", chain + "S"}, {"filter", "FORWARD", chain}}
	var b strings.Builder
	b.WriteString("set -eu\ncommand -v systemctl >/dev/null\ncommand -v flock >/dev/null\ninstall -d -m 700 /run/3x-ui-manager\nexec 9>/run/3x-ui-manager/relay.lock\nflock -w 10 9 || { echo 'relay operation busy' >&2; exit 1; }\n")
	b.WriteString(managerRelayNFTCompatibility(ip, id))
	// Never migrate an installed relay across firewall backends implicitly.
	fmt.Fprintf(&b, "if [ -f %s ] && grep -Fq '# XUI_RELAY_BACKEND_NFT' %s; then\n", path, path)
	b.WriteString(managerRelayNativeScript(id, ip, ports, install, path, unit, sysctl))
	b.WriteString("exit 0\nfi\n")
	if install {
		fmt.Fprintf(&b, "if [ ! -e %s ] && [ ! -e /etc/systemd/system/%s ] && command -v nft >/dev/null && command -v awk >/dev/null && relay_nft_compatible && [ -z \"$(cat /proc/net/ip_tables_names /proc/net/ip6_tables_names 2>/dev/null || :)\" ] && [ \"$(sysctl -n %s 2>/dev/null)\" = 1 ]; then\n", path, unit, strings.TrimSuffix(sysctl, "=1"))
		// Avoid taking ownership when another relay's service is present,
		// even if a firewall reload temporarily removed all live tables.
		b.WriteString("other=0\nfor file in /etc/3x-ui-manager/relay-*.sh; do [ ! -e \"$file\" ] || other=1; done\nif [ \"$other\" -eq 0 ]; then\n")
		b.WriteString(managerRelayNativeScript(id, ip, ports, true, path, unit, sysctl))
		b.WriteString("exit 0\nfi\nfi\n")
	}
	if install {
		// Avoid silently introducing iptables beside a native relay on the host.
		// That would invalidate the native relay's safety checks.
		b.WriteString("for file in /etc/3x-ui-manager/relay-*.sh; do\n  if [ -f \"$file\" ] && grep -Fq '# XUI_RELAY_BACKEND_NFT' \"$file\"; then echo 'native relay already present; mixed relay backends are unsupported' >&2; exit 1; fi\ndone\n")
	}
	b.WriteString("command -v " + cmd + " >/dev/null\n")
	if !install {
		fmt.Fprintf(&b, "if [ -f %s ] && ! grep -Fq 'sysctl -w %s' %s; then echo 'relay address family changed; restore original node address before uninstalling' >&2; exit 1; fi\n", path, sysctl, path)
		fmt.Fprintf(&b, "systemctl disable --now %s 2>/dev/null || true\n", unit)
		for _, h := range hooks {
			fmt.Fprintf(&b, "while %s -w -t %s -C %s -j %s 2>/dev/null; do %s -w -t %s -D %s -j %s; done\n", cmd, h.table, h.hook, h.chain, cmd, h.table, h.hook, h.chain)
			fmt.Fprintf(&b, "if %s -w -t %s -L %s >/dev/null 2>&1; then %s -w -t %s -F %s; %s -w -t %s -X %s; fi\n", cmd, h.table, h.chain, cmd, h.table, h.chain, cmd, h.table, h.chain)
		}
		fmt.Fprintf(&b, "rm -f %s /etc/systemd/system/%s\nsystemctl daemon-reload\n", path, unit)
		return b.String(), nil
	}
	// Reject local socket and other managed relay collisions before changing rules.
	if len(ports) > 0 {
		b.WriteString("command -v ss >/dev/null || { echo 'iproute2 (ss) is required for relay port checks' >&2; exit 1; }\ncommand -v awk >/dev/null\n")
		fmt.Fprintf(&b, "nat_rules=$(%s -w -t nat -S)\n", cmd)
		for _, port := range ports {
			for _, proto := range []string{"tcp", "udp"} {
				flag := "-ltn"
				if proto == "udp" {
					flag = "-lun"
				}
				fmt.Fprintf(&b, "listeners=$(ss -H %s 'sport = :%d')\n[ -z \"$listeners\" ] || { echo 'relay port %d/%s is occupied by a local listener' >&2; exit 1; }\n", flag, port, port, proto)
				fmt.Fprintf(&b, "if printf '%%s\\n' \"$nat_rules\" | awk -v own='%sD' -v port='%d' -v proto='%s' '$1 == \"-A\" && $2 ~ /^XMGR_[0-9]+D$/ && $2 != own { p = d = 0; for (i=3;i<NF;i++) { if ($i==\"-p\" && $(i+1)==proto) p=1; if ($i==\"--dport\" && $(i+1)==port) d=1 } if (p && d) found=1 } END { exit !found }'; then echo 'relay port %d/%s is owned by another relay' >&2; exit 1; fi\n", chain, port, proto, port, proto)
			}
		}
	}
	// Replace only our chains in restore batches. A table is committed as a
	// unit, so there is no interval with an empty live relay chain.
	var nat, filter strings.Builder
	fmt.Fprintf(&nat, "*nat\n:%sD - [0:0]\n:%sS - [0:0]\n-F %sD\n-F %sS\n", chain, chain, chain, chain)
	fmt.Fprintf(&filter, "*filter\n:%s - [0:0]\n-F %s\n", chain, chain)
	for _, port := range ports {
		for _, proto := range []string{"tcp", "udp"} {
			fmt.Fprintf(&nat, "-A %sD -p %s -m addrtype --dst-type LOCAL --dport %d -j DNAT --to-destination %s\n", chain, proto, port, ip)
			fmt.Fprintf(&nat, "-A %sS -p %s -d %s --dport %d -m conntrack --ctstate DNAT -j MASQUERADE\n", chain, proto, ip, port)
			fmt.Fprintf(&filter, "-A %s -p %s -d %s --dport %d -m conntrack --ctstate DNAT --ctdir ORIGINAL --ctorigdstport %d -j ACCEPT\n-A %s -p %s -s %s --sport %d -m conntrack --ctstate DNAT --ctdir REPLY --ctorigdstport %d -j ACCEPT\n", chain, proto, ip, port, port, chain, proto, ip, port, port)
		}
	}
	var rules strings.Builder
	rules.WriteString("#!/bin/sh\nset -eu\n# XUI_RELAY_HEALTH_V1\n")
	fmt.Fprintf(&rules, "# XUI_RELAY_CONFIG %s\n", managerRelayFingerprint(ip, ports))
	// The check path never mutates rules or resets packet counters.
	rules.WriteString("if [ \"$#\" -gt 0 ] && [ \"$1\" = --check ]; then\n")
	fmt.Fprintf(&rules, "  %s -w 5 -t nat -S >/dev/null\n  %s -w 5 -t filter -S >/dev/null\n", cmd, cmd)
	fmt.Fprintf(&rules, "  forwarding=$(sysctl -n %s)\n  [ \"$forwarding\" = 1 ] || exit 42\n", strings.TrimSuffix(sysctl, "=1"))
	for _, h := range hooks {
		fmt.Fprintf(&rules, "  %s -w 5 -t %s -C %s -j %s || exit 42\n", cmd, h.table, h.hook, h.chain)
		expected := len(ports) * 2
		if h.table == "filter" {
			expected *= 2
		}
		fmt.Fprintf(&rules, "  actual=$(%s -w 5 -t %s -S %s) || exit 42\n  count=$(printf '%%s\\n' \"$actual\" | awk '$1 == \"-A\" { n++ } END { print n+0 }')\n  [ \"$count\" -eq %d ] || exit 42\n", cmd, h.table, h.chain, expected)
	}
	for _, batch := range []struct{ table, content string }{{"nat", nat.String()}, {"filter", filter.String()}} {
		for _, line := range strings.Split(batch.content, "\n") {
			if strings.HasPrefix(line, "-A ") {
				fmt.Fprintf(&rules, "  %s -w 5 -t %s -C %s || exit 42\n", cmd, batch.table, strings.TrimPrefix(line, "-A "))
			}
		}
	}
	rules.WriteString("  exit 0\nfi\n")
	fmt.Fprintf(&rules, "# sysctl -w %s\ncommand -v %s-restore >/dev/null\n", sysctl, cmd)
	rules.WriteString("umask 077\nwork=$(mktemp -d /run/3x-ui-relay.XXXXXX)\ntrap 'rm -rf \"$work\"' 0\ntrap 'exit 1' HUP INT TERM\n")
	fmt.Fprintf(&rules, "cat > \"$work/nat\" <<'XUI_NAT'\n%sXUI_NAT\ncat > \"$work/filter\" <<'XUI_FILTER'\n%sXUI_FILTER\n", nat.String(), filter.String())
	for _, h := range hooks {
		fmt.Fprintf(&rules, "if ! %s -w 5 -t %s -C %s -j %s 2>/dev/null; then printf '%%s\\n' '-I %s 1 -j %s' >> \"$work/%s\"; fi\n", cmd, h.table, h.hook, h.chain, h.hook, h.chain, h.table)
	}
	rules.WriteString("printf 'COMMIT\\n' >> \"$work/nat\"\nprintf 'COMMIT\\n' >> \"$work/filter\"\n")
	// Validate both tables before the first live change. Filter goes first:
	// a failed filter restore must not expose any new DNAT destination.
	for _, table := range []string{"filter", "nat"} {
		fmt.Fprintf(&rules, "%s-restore --wait 5 --noflush --test < \"$work/%s\"\n", cmd, table)
	}
	fmt.Fprintf(&rules, "sysctl -w %s >/dev/null\n", sysctl)
	for _, table := range []string{"filter", "nat"} {
		fmt.Fprintf(&rules, "%s-restore --wait 5 --noflush < \"$work/%s\"\n", cmd, table)
	}
	for _, h := range hooks {
		fmt.Fprintf(&rules, "%s -w 5 -t %s -C %s -j %s\n", cmd, h.table, h.hook, h.chain)
	}
	var cleanup strings.Builder
	for _, h := range hooks {
		fmt.Fprintf(&cleanup, "    while %s -w -t %s -C %s -j %s 2>/dev/null; do %s -w -t %s -D %s -j %s || { ok=0; break; }; done\n", cmd, h.table, h.hook, h.chain, cmd, h.table, h.hook, h.chain)
		fmt.Fprintf(&cleanup, "    if %s -w -t %s -L %s >/dev/null 2>&1; then %s -w -t %s -F %s && %s -w -t %s -X %s || ok=0; fi\n", cmd, h.table, h.chain, cmd, h.table, h.chain, cmd, h.table, h.chain)
	}
	managerRelayDeploy(&b, id, path, unit, sysctl, rules.String(), cleanup.String())
	return b.String(), nil
}

func managerRelayDeploy(b *strings.Builder, id int, path, unit, sysctl, rules, cleanup string) {
	// Stage files and keep a private snapshot of the previous service.
	// Rollback never flushes the host firewall or restores unrelated rules.
	b.WriteString("install -d -m 700 /etc/3x-ui-manager\numask 077\n")
	fmt.Fprintf(b, "script=%s\nunit=%s\nunitfile=/etc/systemd/system/%s\n", path, unit, unit)
	fmt.Fprintf(b, "if [ -f \"$script\" ] && ! grep -Fq 'sysctl -w %s' \"$script\"; then echo 'relay address family changed; uninstall before changing family' >&2; exit 1; fi\n", sysctl)
	b.WriteString("backup=$(mktemp -d /etc/3x-ui-manager/.relay-backup.XXXXXX)\nold=0\nwas_enabled=0\nif [ -e \"$script\" ] || [ -e \"$unitfile\" ]; then\n  if [ ! -f \"$script\" ] || [ ! -f \"$unitfile\" ]; then echo 'incomplete relay installation; uninstall before retrying' >&2; rm -rf \"$backup\"; exit 1; fi\n  cp -p \"$script\" \"$backup/script\"\n  cp -p \"$unitfile\" \"$backup/unit\"\n  old=1\n  if systemctl is-enabled --quiet \"$unit\"; then was_enabled=1; fi\nfi\n")
	b.WriteString("rollback() {\n  rc=$?\n  trap - 0 HUP INT TERM\n  if [ \"$rc\" -eq 0 ]; then rm -rf \"$backup\"; exit 0; fi\n  ok=1\n  echo 'relay apply failed; restoring previous configuration' >&2\n  if [ \"$old\" -eq 1 ]; then\n    cp -p \"$backup/script\" \"$script\" || ok=0\n    cp -p \"$backup/unit\" \"$unitfile\" || ok=0\n    systemctl daemon-reload || ok=0\n    if [ \"$ok\" -eq 1 ]; then systemctl restart \"$unit\" || ok=0; fi\n    if [ \"$was_enabled\" -eq 1 ]; then systemctl enable \"$unit\" || ok=0; else systemctl disable \"$unit\" || ok=0; fi\n  else\n    systemctl disable --now \"$unit\" 2>/dev/null || :\n")
	b.WriteString(cleanup)
	b.WriteString("    rm -f \"$script\" \"$unitfile\" || ok=0\n    systemctl daemon-reload || ok=0\n  fi\n  if [ \"$ok\" -eq 1 ]; then rm -rf \"$backup\"; echo 'relay rollback completed' >&2; else echo \"relay rollback incomplete; backup: $backup\" >&2; fi\n  exit \"$rc\"\n}\ntrap rollback 0\ntrap 'exit 129' HUP\ntrap 'exit 130' INT\ntrap 'exit 143' TERM\n")
	fmt.Fprintf(b, "cat > \"$backup/new-script\" <<'XUI_RULES'\n%sXUI_RULES\nchmod 700 \"$backup/new-script\"\n", rules)
	fmt.Fprintf(b, "cat > \"$backup/new-unit\" <<'XUI_UNIT'\n[Unit]\nDescription=3x-ui manager relay %d\nWants=network-online.target\nAfter=network-online.target\nStartLimitIntervalSec=120\nStartLimitBurst=3\n[Service]\nType=oneshot\nExecStart=%s\nRemainAfterExit=yes\nTimeoutStartSec=30\n[Install]\nWantedBy=multi-user.target\nXUI_UNIT\n", id, path)
	b.WriteString("sh -n \"$backup/new-script\"\ninstall -m 700 \"$backup/new-script\" \"$script\"\ninstall -m 644 \"$backup/new-unit\" \"$unitfile\"\nsystemctl daemon-reload\n")
	fmt.Fprintf(b, "if ! systemctl restart %s; then journalctl -u %s -n 12 --no-pager -o cat >&2 || :; exit 1; fi\nsystemctl enable %s\n", unit, unit, unit)
}

func managerSSH(parent context.Context, r model.ManagerRelay, script string) error {
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	secret, err := nodetoken.Decrypt(-r.ID, r.Credential)
	if err != nil {
		return err
	}
	var auth ssh.AuthMethod
	if r.KeyAuth {
		key, err := ssh.ParsePrivateKey([]byte(secret))
		if err != nil {
			return fmt.Errorf("invalid private key")
		}
		auth = ssh.PublicKeys(key)
	} else {
		auth = ssh.Password(secret)
	}
	cfg := &ssh.ClientConfig{User: r.Username, Auth: []ssh.AuthMethod{auth}, Timeout: 15 * time.Second, HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if subtle.ConstantTimeCompare([]byte(ssh.FingerprintSHA256(key)), []byte(r.HostKey)) != 1 {
			return fmt.Errorf("SSH host key mismatch")
		}
		return nil
	}}
	addr := net.JoinHostPort(r.Address, strconv.Itoa(r.SSHPort))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(45 * time.Second))
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()
	c, ch, req, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		return fmt.Errorf("SSH authentication or host key verification failed: %w", err)
	}
	client := ssh.NewClient(c, ch, req)
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	session.Stdin = strings.NewReader(script)
	session.Stdout = io.Discard
	var diagnostic managerRelayDiagnostic
	session.Stderr = &diagnostic
	if err := session.Run("sh -s"); err != nil {
		if detail := strings.TrimSpace(diagnostic.String()); detail != "" {
			return fmt.Errorf("relay command failed: %w: %s", err, detail)
		}
		return fmt.Errorf("relay command failed: %w", err)
	}
	return nil
}

// managerRelayDiagnostic bounds remote stderr so a noisy host cannot grow memory.
type managerRelayDiagnostic struct {
	strings.Builder
}

func (d *managerRelayDiagnostic) Write(p []byte) (int, error) {
	const limit = 4096
	if remaining := limit - d.Len(); remaining > 0 {
		if remaining > len(p) {
			remaining = len(p)
		}
		_, _ = d.Builder.Write(p[:remaining])
	}
	return len(p), nil
}

// Schedule checks in the existing Manager queue, sharing the same active key
// and resource locks as manual relay operations and subscription rotation.
// Called with managerMu held by schedule.
func (s *ManagerService) scheduleRelayHealth() {
	db := database.GetDB()
	recent := db.Model(&model.ManagerOperation{}).Select("relay_id").
		Where("relay_id > 0 AND (state IN ? OR created_at > ?)", []string{"queued", "running"}, time.Now().Add(-5*time.Minute).UnixMilli())
	var relays []model.ManagerRelay
	if err := db.Where("installed = ? AND id NOT IN (?)", true, recent).Order("COALESCE((SELECT MAX(created_at) FROM manager_operations WHERE relay_id = manager_relays.id), 0)").Order("id").Limit(4).Find(&relays).Error; err != nil {
		logger.Warning("manager relay health schedule:", err)
		return
	}
	for _, r := range relays {
		key := fmt.Sprintf("relay/%d", r.ID)
		op := model.ManagerOperation{UserID: r.UserID, RelayID: r.ID, Kind: "relay-health", State: "queued", ActiveKey: &key, Total: 1}
		if err := db.Create(&op).Error; err != nil {
			logger.Warning("manager relay health enqueue:", err)
		}
	}
}

func managerRelayHealthScript(id int, expected string) (string, error) {
	if id < 1 {
		return "", fmt.Errorf("invalid relay ID")
	}
	if decoded, err := hex.DecodeString(expected); err != nil || len(decoded) != sha256.Size {
		return "", fmt.Errorf("invalid relay configuration fingerprint")
	}
	path := fmt.Sprintf("/etc/3x-ui-manager/relay-%d.sh", id)
	unit := fmt.Sprintf("3x-ui-manager-relay-%d.service", id)
	return fmt.Sprintf("set -eu\ncommand -v systemctl >/dev/null\ncommand -v flock >/dev/null\ninstall -d -m 700 /run/3x-ui-manager\nexec 9>/run/3x-ui-manager/relay.lock\nflock -w 10 9 || exit 1\n[ -x %s ] || exit 42\ngrep -Fxq '# XUI_RELAY_HEALTH_V1' %s || exit 42\ngrep -Fxq '# XUI_RELAY_CONFIG %s' %s || exit 42\nsystemctl is-enabled --quiet %s || exit 42\nsystemctl is-active --quiet %s || exit 42\n%s --check\n", path, path, expected, path, unit, unit, path), nil
}

// managerRelayNativeScript uses the same service and rollback path as legacy
// relay. A dedicated table is replaced in a single nft transaction.
func managerRelayNativeScript(id int, ip netip.Addr, ports []int, install bool, path, unit, sysctl string) string {
	family := "ip"
	if ip.Is6() {
		family = "ip6"
	}
	table := fmt.Sprintf("xui_relay_%d", id)
	var b, rules, batch strings.Builder
	b.WriteString("command -v nft >/dev/null\ncommand -v awk >/dev/null\n")
	fmt.Fprintf(&b, "if [ -f %s ] && ! grep -Fq 'sysctl -w %s' %s; then echo 'relay address family changed' >&2; exit 1; fi\n", path, sysctl, path)
	if !install {
		fmt.Fprintf(&b, "nft list tables >/dev/null\nsystemctl disable --now %s\nif nft list table %s %s >/dev/null 2>&1; then nft delete table %s %s; fi\nrm -f %s %s.nft-state /etc/systemd/system/%s\nsystemctl daemon-reload\n", unit, family, table, family, table, path, path, unit)
		return b.String()
	}
	// A foreign table may contain a forward policy that our own accept
	// verdict cannot override. Fail closed instead of changing that policy.
	b.WriteString("relay_nft_compatible || { echo 'native relay conflicts with another nftables table' >&2; exit 1; }\n")
	b.WriteString("[ -z \"$(cat /proc/net/ip_tables_names /proc/net/ip6_tables_names 2>/dev/null || :)\" ] || { echo 'native relay conflicts with legacy iptables' >&2; exit 1; }\n")
	if len(ports) > 0 {
		b.WriteString("command -v ss >/dev/null\n")
		for _, port := range ports {
			fmt.Fprintf(&b, "listeners=$(ss -H -ltn 'sport = :%d')\n[ -z \"$listeners\" ] || { echo 'native relay TCP port %d occupied' >&2; exit 1; }\nlisteners=$(ss -H -lun 'sport = :%d')\n[ -z \"$listeners\" ] || { echo 'native relay UDP port %d occupied' >&2; exit 1; }\n", port, port, port, port)
		}
	}
	fmt.Fprintf(&batch, "add table %s %s\n", family, table)
	fmt.Fprintf(&batch, "add chain %s %s prerouting { type nat hook prerouting priority -100; policy accept; }\n", family, table)
	fmt.Fprintf(&batch, "add chain %s %s postrouting { type nat hook postrouting priority 100; policy accept; }\n", family, table)
	for _, port := range ports {
		for _, proto := range []string{"tcp", "udp"} {
			fmt.Fprintf(&batch, "add rule %s %s prerouting fib daddr type local %s dport %d counter dnat to %s\n", family, table, proto, port, ip)
			fmt.Fprintf(&batch, "add rule %s %s postrouting %s daddr %s %s dport %d ct status dnat ct direction original counter masquerade\n", family, table, family, ip, proto, port)
		}
	}
	rules.WriteString("#!/bin/sh\nset -eu\n# XUI_RELAY_HEALTH_V1\n# XUI_RELAY_BACKEND_NFT\n")
	fmt.Fprintf(&rules, "# XUI_RELAY_CONFIG %s\n", managerRelayFingerprint(ip, ports))
	fmt.Fprintf(&rules, "# sysctl -w %s\n", sysctl)
	rules.WriteString(managerRelayNFTCompatibility(ip, id))
	rules.WriteString("relay_nft_compatible || { echo 'foreign nftables table present' >&2; exit 1; }\n")
	rules.WriteString("[ -z \"$(cat /proc/net/ip_tables_names /proc/net/ip6_tables_names 2>/dev/null || :)\" ] || exit 1\n")
	// Compare a stateless canonical snapshot rather than packet counters.
	fmt.Fprintf(&rules, "if [ \"$#\" -gt 0 ] && [ \"$1\" = --check ]; then\n  forwarding=$(sysctl -n %s)\n  [ \"$forwarding\" = 1 ] || exit 42\n  [ -f %s.nft-state ] || exit 42\n  current=$(nft --stateless --numeric list table %s %s) || exit 42\n  [ \"$current\" = \"$(cat %s.nft-state)\" ] || exit 42\n  exit 0\nfi\n", strings.TrimSuffix(sysctl, "=1"), path, family, table, path)
	rules.WriteString("umask 077\nwork=$(mktemp -d /run/3x-ui-relay.XXXXXX)\ntrap 'rm -rf \"$work\"' 0\ntrap 'exit 1' HUP INT TERM\n")
	fmt.Fprintf(&rules, "if nft list table %s %s >/dev/null 2>&1; then echo 'delete table %s %s' > \"$work/rules\"; else : > \"$work/rules\"; fi\ncat >> \"$work/rules\" <<'XUI_NFT'\n%sXUI_NFT\nnft --check --file \"$work/rules\"\nsysctl -w %s >/dev/null\nnft --file \"$work/rules\"\nnft --stateless --numeric list table %s %s > \"$work/state\"\ninstall -m 600 \"$work/state\" %s.nft-state\n", family, table, family, table, batch.String(), sysctl, family, table, path)
	cleanup := fmt.Sprintf("    if nft list table %s %s >/dev/null 2>&1; then nft delete table %s %s || ok=0; fi\n    rm -f %s.nft-state || ok=0\n", family, table, family, table, path)
	managerRelayDeploy(&b, id, path, unit, sysctl, rules.String(), cleanup)
	return b.String()
}

// managerRelayNFTCompatibility deliberately shares the managed firewall's
// table name. Its input-only hook does not control forwarded traffic.
// Unknown tables or additional hooks remain a hard conflict.
func managerRelayNFTCompatibility(ip netip.Addr, id int) string {
	family := "ip"
	if ip.Is6() {
		family = "ip6"
	}
	return fmt.Sprintf("relay_nft_compatible() {\n  tables=$(nft list tables) || return 1\n  foreign=$(printf '%%s\\n' \"$tables\" | awk 'NF && $0 != \"table %s xui_relay_%d\" && $0 != \"table inet %s\"') || return 1\n  [ -z \"$foreign\" ] || return 1\n  if printf '%%s\\n' \"$tables\" | grep -Fxq 'table inet %s'; then\n    panel=$(nft --numeric list table inet %s) || return 1\n    printf '%%s\\n' \"$panel\" | awk '/[[:space:]]hook[[:space:]]/ { if ($0 ~ /^[[:space:]]*type filter hook input[[:space:]]/) input++; else bad=1 } END { exit !(input == 1 && !bad) }' || return 1\n  fi\n  return 0\n}\n", family, id, managedNftTable, managedNftTable, managedNftTable)
}
