#!/usr/bin/env bash
# Test only disposable network namespaces, never the runner's firewall.
set -euo pipefail
rules=$(realpath "$1")
testbin=$(realpath "$2")
family="${3:-ip}"
endpoint=$(realpath "$4")
[[ "$family" == ip || "$family" == inet ]]
test -x "$endpoint"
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
if [[ "$family" == inet ]]; then
    ip -n "$server" -6 addr add 2001:db8::1/64 dev tt-s nodad
    ip -n "$server" -6 addr add 2001:db8::3/64 dev tt-s nodad
    ip -n "$client" -6 addr add 2001:db8::2/64 dev tt-c nodad
fi
ip netns exec "$server" nft -c -f "$rules"
ip netns exec "$server" env XUI_TEST_TRUSTTUNNEL_FAMILY="$family" XUI_TEST_TRUSTTUNNEL_NFT=apply "$testbin" -test.run '^TestTrustTunnelNFTNamespace$' -test.v
ip netns exec "$server" nft list table "$family" xui_tt_42
cat > "$work/server.py" <<'PY'
import selectors
import socket
import sys
from pathlib import Path
sel = selectors.DefaultSelector()
family = socket.AF_INET6 if sys.argv[2] == "inet" else socket.AF_INET
host = "::" if family == socket.AF_INET6 else "0.0.0.0"
udp = socket.socket(family, socket.SOCK_DGRAM)
if family == socket.AF_INET6:
    udp.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 0)
udp.bind((host, 18200))
sel.register(udp, selectors.EVENT_READ, "udp")
tcp = socket.socket(family)
if family == socket.AF_INET6:
    tcp.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 0)
tcp.bind((host, 18200))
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
ip netns exec "$server" python3 "$work/server.py" "$work/ready" "$family" &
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
ip netns exec "$client" python3 - "$family" <<'PY'
import socket
import sys
def udp_echo(address, expected):
    family = socket.AF_INET6 if ":" in address[0] else socket.AF_INET
    with socket.socket(family, socket.SOCK_DGRAM) as sock:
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
public, other = ("2001:db8::1", "2001:db8::3") if sys.argv[1] == "inet" else ("192.0.2.1", "192.0.2.3")
udp_echo((public, 443), True)
udp_echo((public, 18200), False)
udp_echo((other, 443), False)
if sys.argv[1] == "inet":
    udp_echo(("192.0.2.1", 443), False)
    udp_echo(("192.0.2.1", 18200), False)
for host in {public, "192.0.2.1"}:
    try:
        with socket.create_connection((host, 18200), timeout=1.5):
            raise AssertionError("internal TCP port reachable externally")
    except (TimeoutError, ConnectionRefusedError):
        pass
PY
kill "$pid"
wait "$pid" || true
pid=""
ip netns exec "$server" env XUI_TEST_TRUSTTUNNEL_FAMILY="$family" XUI_TEST_TRUSTTUNNEL_NFT=remove "$testbin" -test.run '^TestTrustTunnelNFTNamespace$' -test.v
echo "UDP redirect, reverse NAT, address isolation and internal TCP/UDP guard passed"

# Exercise the real official endpoint, manager lifecycle and authenticated
# client over the same isolated interfaces, after removing the echo fixture.
mkdir -m 700 "$work/native"
ip netns exec "$server" env XUI_TEST_TRUSTTUNNEL_FAMILY="$family" XUI_TEST_TRUSTTUNNEL_NATIVE=server XUI_TEST_TRUSTTUNNEL_WORK="$work/native" TRUSTTUNNEL_TEST_BINARY="$endpoint" "$testbin" -test.run '^TestTrustTunnelOfficialRedirectNamespace$' -test.v &
pid=$!
for _ in $(seq 1 200); do
    [[ -e "$work/native/ready" ]] && break
    kill -0 "$pid"
    sleep 0.1
done
test -e "$work/native/ready"
ip netns exec "$client" env XUI_TEST_TRUSTTUNNEL_FAMILY="$family" XUI_TEST_TRUSTTUNNEL_NATIVE=client XUI_TEST_TRUSTTUNNEL_WORK="$work/native" "$testbin" -test.run '^TestTrustTunnelOfficialRedirectNamespace$' -test.v
touch "$work/native/stop"
wait "$pid"
pid=""
echo "Official TrustTunnel authenticated QUIC, combined metrics and runtime cleanup passed ($family)"
