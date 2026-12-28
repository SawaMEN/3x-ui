package zapret2

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFirewallBatchReplacesOnlyOwnedTable(t *testing.T) {
	p, err := Parse("test", map[string]any{"port": 15900})
	if err != nil {
		t.Fatal(err)
	}
	plans, err := AssignQueues([]Plan{p})
	if err != nil {
		t.Fatal(err)
	}
	batch := firewallBatch(true, plans)
	if !strings.HasPrefix(batch, "delete table inet xui_zapret2\ntable inet xui_zapret2 {") {
		t.Fatalf("replacement must be a single transaction: %s", batch)
	}
	if strings.Contains(firewallBatch(false, plans), "delete table") {
		t.Fatal("first install must not delete an absent table")
	}
	if firewallBatch(true, nil) != "delete table inet xui_zapret2\n" || firewallBatch(false, nil) != "" {
		t.Fatal("unexpected cleanup batch")
	}
}

func TestFirewallTransactionChecksAndPreservesExistingRules(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux nftables")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("NFT_TEST_LOG", filepath.Join(dir, "calls"))
	t.Setenv("NFT_TEST_BATCH", filepath.Join(dir, "batch"))
	mock := `#!/bin/sh
printf '%s\n' "$*" >> "$NFT_TEST_LOG"
case "$*" in
  'list tables')
    [ "${NFT_TEST_FAIL_LIST:-0}" = 0 ] || exit 1
    printf '%s\n' 'table inet xui_zapret2' 'table inet unrelated'
    ;;
  '-c -f -')
    cat > "$NFT_TEST_BATCH"
    exit 1
    ;;
  '-f -')
    cat > "$NFT_TEST_BATCH"
    ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "nft"), []byte(mock), 0o700); err != nil {
		t.Fatal(err)
	}
	p, _ := Parse("test", map[string]any{"port": 15900})
	plans, _ := AssignQueues([]Plan{p})
	if err := changeRules(context.Background(), plans, true); err == nil {
		t.Fatal("failed nft validation was not reported")
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil || string(calls) != "list tables\n-c -f -\n" {
		t.Fatalf("validation performed a live mutation: %q, %v", calls, err)
	}
	if err := installRules(context.Background(), plans); err != nil {
		t.Fatal(err)
	}
	batch, err := os.ReadFile(filepath.Join(dir, "batch"))
	if err != nil || !strings.HasPrefix(string(batch), "delete table inet xui_zapret2\ntable inet xui_zapret2") || strings.Contains(string(batch), "unrelated") {
		t.Fatalf("unexpected replacement batch: %q, %v", batch, err)
	}
	t.Setenv("NFT_TEST_FAIL_LIST", "1")
	if err := dropRules(context.Background()); err == nil {
		t.Fatal("table inspection failure must not look like successful cleanup")
	}
}
