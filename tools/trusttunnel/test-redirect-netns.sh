#!/usr/bin/env bash
# Test only disposable network namespaces, never the runner's firewall.
set -euo pipefail
rules=$(realpath "$1")
testbin=$(realpath "$2")
server="xui-tt-server-$$"
client="xui-tt-client-$$"
work=$(mktemp -d)
pid=""
cleanup() {
    if [[ -n "$pid" ]]; then kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi
    ip netns del "$client" 2>/dev/null || true
    ip netns del "$server" 2>/dev/null || true
    rm -rf "$work"
}
trap cleanup EXIT
ip netns add "$server"
ip netns add "$client"
ip -n "$server" link set lo up
ip -n "$client" link set lo up
ip -n "$server" link add tt-s type veth peer name tt-c netns "$client"
ip -n "$server" addr add 192.0.2.1/24 dev tt-s
ip -n "$server" addr add 192.0.2.3/24 dev tt-s
ip -n "$client" addr add 192.0.2.2/24 dev tt-c
ip -n "$server" link set tt-s up
ip -n "$client" link set tt-c up
ip netns exec "$server" nft -c -f "$rules"
ip netns exec "$server" env XUI_TEST_TRUSTTUNNEL_NFT=apply "$testbin" -test.run '^TestTrustTunnelNFTNamespace$' -test.v
ip netns exec "$server" nft list table ip xui_tt_42
cat > "$work/server.py" <<'PY'
import selectors
import socket
import sys
from pathlib import Path
sel = selectors.DefaultSelector()
udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
udp.bind(("0.0.0.0", 18200))
sel.register(udp, selectors.EVENT_READ, "udp")
tcp = socket.socket()
tcp.bind(("0.0.0.0", 18200))
tcp.listen()
sel.register(tcp, selectors.EVENT_READ, "tcp")
Path(sys.argv[1]).touch()
while True:
    for key, _ in sel.select():
        if key.data == "udp":
            data, address = udp.recvfrom(1024)
            udp.sendto(data, address)
        else:
            conn, _ = tcp.accept()
            with conn:
                conn.sendall(b"ok")
PY
ip netns exec "$server" python3 "$work/server.py" "$work/ready" &
pid=$!
for _ in $(seq 1 50); do
    [[ -e "$work/ready" ]] && break
    kill -0 "$pid"
    sleep 0.1
done
test -e "$work/ready"
# HAProxy must still be able to reach the internal TCP listener.
ip netns exec "$server" python3 - <<'PY'
import socket
with socket.create_connection(("127.0.0.1", 18200), timeout=2) as conn:
    assert conn.recv(2) == b"ok"
PY
ip netns exec "$client" python3 - <<'PY'
import socket
def udp_echo(address, expected):
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        sock.settimeout(1.5)
        sock.connect(address)
        sock.send(b"redirect-test")
        try:
            result = sock.recv(1024)
        except (TimeoutError, ConnectionRefusedError):
            if expected:
                raise
            return
        assert expected and result == b"redirect-test", f"unexpected UDP reachability: {address}"
udp_echo(("192.0.2.1", 443), True)
udp_echo(("192.0.2.1", 18200), False)
udp_echo(("192.0.2.3", 443), False)
try:
    with socket.create_connection(("192.0.2.1", 18200), timeout=1.5):
        raise AssertionError("internal TCP port reachable externally")
except (TimeoutError, ConnectionRefusedError):
    pass
PY
kill "$pid"
wait "$pid" || true
pid=""
ip netns exec "$server" env XUI_TEST_TRUSTTUNNEL_NFT=remove "$testbin" -test.run '^TestTrustTunnelNFTNamespace$' -test.v
echo "UDP redirect, reverse NAT, address isolation and internal TCP/UDP guard passed"
