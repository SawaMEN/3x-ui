# Invoked by the panel with fixed source revisions and managed paths.
set -euo pipefail

stage() {
	printf '3XUI_OLCRTC_STAGE=%s\n' "$1"
	if [ -n "${OLCRTC_STAGE_FILE:-}" ]; then printf '%s\n' "$1" > "$OLCRTC_STAGE_FILE.new"; mv -f "$OLCRTC_STAGE_FILE.new" "$OLCRTC_STAGE_FILE"; fi
}

install_packages() {
	case "$OLCRTC_PACKAGE_MANAGER" in
		pacman) pacman -S --noconfirm --needed ca-certificates curl git tar xz iproute2 iptables nftables util-linux procps-ng coreutils grep sed ;;
		apt)
			apt-get -o Acquire::Retries=3 -o DPkg::Lock::Timeout=60 update
			DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=60 install -y --no-install-recommends \
				ca-certificates curl git tar xz-utils iproute2 iptables nftables util-linux procps coreutils grep sed
			;;
		*) printf '%s\n' 'Unsupported package manager' >&2; return 1 ;;
	esac
}

need_root() {
	test "$EUID" -eq 0
}

managed_toolchain() {
	local arch checksum cache archive
	case "$(uname -m)" in
		x86_64) arch=amd64; checksum=7226736c2339719cda28fbf3a54d71aa63bcefe376e98cef00034268dab24840 ;;
		aarch64) arch=arm64; checksum=3392582988a273a87ab5043ee1b2c9c17a2c3c00580bf9326c47a2e0aaaeac92 ;;
		*) printf '%s\n' 'Unsupported toolchain architecture' >&2; return 1 ;;
	esac
	cache="/opt/3x-ui/olcrtc/toolchains/go1.27.4-$arch"
	if [ ! -x "$cache/go/bin/go" ] || [ "$(cat "$cache/checksum" 2>/dev/null || true)" != "$checksum" ]; then
		archive="$work/go.tar.gz"
		curl -fsSL --retry 3 --connect-timeout 15 --max-time 300 "https://go.dev/dl/go1.27.4.linux-$arch.tar.gz" -o "$archive"
		printf '%s  %s\n' "$checksum" "$archive" | sha256sum -c -
		mkdir -p -m 0700 "$cache"
		tar -C "$cache" -xzf "$archive"
		printf '%s\n' "$checksum" > "$cache/checksum"
	fi
	export PATH="$cache/go/bin:$PATH"
	managed_build_environment "$arch" /opt/3x-ui/olcrtc/cache
}

managed_build_environment() {
	local arch="$1" cache="$2"
	# systemd does not set HOME for a system service without User=. Never use
	# Go's home-relative defaults or the panel's runtime/cache settings.
	mkdir -p -m 0700 "$cache" "$cache/build" "$cache/modules" "$cache/gopath"
	unset GOROOT GOTOOLDIR GOEXPERIMENT
	export GOTOOLCHAIN=local GOENV=off GOWORK=off GOFLAGS=
	export GOPATH="$cache/gopath" GOCACHE="$cache/build" GOMODCACHE="$cache/modules"
	export GOOS=linux GOARCH="$arch" GOAMD64=v1 GOARM64=v8.0 CGO_ENABLED=0
	export GOMAXPROCS=2 GOMEMLIMIT=256MiB GOGC=80
	GO_BUILD_P=1
}

managed_dependencies() {
	local source="$1" attempt
	for attempt in 1 2 3; do
		if (cd "$source" && go mod download); then return 0; fi
		[ "$attempt" -lt 3 ] || return 1
		sleep "$((attempt * 2))"
	done
}

managed_sources() {
	local repo="$1" revision="$2" dest="$3"
	git init -q "$dest"
	git -C "$dest" remote add origin "$repo"
	git -C "$dest" fetch -q --depth 1 origin "$revision"
	git -C "$dest" checkout -q --detach FETCH_HEAD
	[ "$(git -C "$dest" rev-parse HEAD)" = "$revision" ]
}

# Build and verify the engine in a private workspace. This function has no
# Manager source, service, configuration or deployment dependencies.
# The caller owns the workspace and must not deploy after a failed check.
build_engine() {
	local source="$1" output="$2"
	stage dependencies-server
	managed_dependencies "$source"
	stage build-server
	(cd "$source" && go build -buildvcs=true -trimpath -ldflags '-s -w' -p "${GO_BUILD_P:-2}" -o "$output" ./cmd/olcrtc)
	"$output" --version | grep -F -e "olcrtc $OLCRTC_VERSION" -e "${OLCRTC_REF:0:12}"
}

# Production native path: stage the pinned engine only. The panel owns
# deployment, client data, lifecycle and the durable migration decision.
native_build() {
	need_root
	umask 077
	stage packages
	install_packages
	work="$NATIVE_BUILD_DIR"
	stage toolchain
	managed_toolchain
	stage sources
	managed_sources "$OLCRTC_REPO" "$OLCRTC_REF" "$work/server-src"
	build_engine "$work/server-src" "$work/olcrtc"
	local digest
	digest="$(sha256sum "$work/olcrtc")"
	printf '%s|%s\n' "$OLCRTC_REF" "${digest%% *}" > "$work/engine-revision"
	chmod 0600 "$work/engine-revision"
}
