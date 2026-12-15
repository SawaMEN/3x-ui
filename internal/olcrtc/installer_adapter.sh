# Invoked by the panel with fixed source revisions and managed paths.
set -euo pipefail

stage() {
	printf '3XUI_OLCRTC_STAGE=%s\n' "$1"
	if [ -n "${OLCRTC_STAGE_FILE:-}" ]; then printf '%s\n' "$1" > "$OLCRTC_STAGE_FILE"; fi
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

write_config_if_missing() {
	if [ -f "$CONFIG_PATH" ]; then return; fi
	printf '{"version":1,"name":"OlcRTC","port":%s,"clients":[]}\n' "$PANEL_PORT" > "$CONFIG_PATH"
}

write_panel_env_if_missing() {
	if [ -f "$PANEL_ENV_PATH" ]; then return; fi
	local password
	password="$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')"
	printf "OLCRTC_MANAGER_USER='admin'\nOLCRTC_MANAGER_PASS='%s'\n" "$password" > "$PANEL_ENV_PATH"
}

install_service() {
	cat > "$MANAGED_SERVICE_PATH" <<EOF
[Unit]
Description=OlcRTC Manager
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
Environment=OLCRTC_MANAGER_ADDR=127.0.0.1
EnvironmentFile=-$PANEL_ENV_PATH
UnsetEnvironment=OLCRTC_MANAGER_TLS_CERT OLCRTC_MANAGER_TLS_KEY OLCRTC_MANAGER_PORT OLCRTC_PATH
ExecStart=$MANAGED_BIN_DIR/olcrtc-manager -config $CONFIG_PATH -addr 127.0.0.1
ExecReload=/bin/kill -HUP \$MAINPID
Restart=on-failure
RestartSec=5s
KillMode=mixed
TimeoutStopSec=30s

[Install]
WantedBy=multi-user.target
EOF
	chmod 0644 "$MANAGED_SERVICE_PATH"
	systemctl daemon-reload
	systemctl enable --now olcrtc-manager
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

# Record the reviewed engine revision and the checksum of the built artifact.
# Verify the deployed copy before publishing the record. The existing
# installation transaction owns rollback of this file and both binaries.
write_engine_revision() {
	local built="$1" digest deployed
	digest="$(sha256sum "$built")"
	digest="${digest%% *}"
	deployed="$(sha256sum "$MANAGED_BIN_DIR/olcrtc")"
	[ "$digest" = "${deployed%% *}" ] || return 1
	printf '%s|%s\n' "$OLCRTC_REF" "$digest" > "$work/engine-revision"
	install -m 0600 "$work/engine-revision" "$CONFIG_DIR/.3x-ui-engine-revision.new"
	mv -f "$CONFIG_DIR/.3x-ui-engine-revision.new" "$CONFIG_DIR/.3x-ui-engine-revision"
}

managed_files() {
	files=("$MANAGED_BIN_DIR/olcrtc" "$MANAGED_BIN_DIR/olcrtc-manager" "$CONFIG_PATH" "$PANEL_ENV_PATH" "$CONFIG_DIR/.3x-ui-revisions" "$MANAGED_SERVICE_PATH" "$CONFIG_DIR/.3x-ui-engine-revision")
}

cleanup_transaction() {
	local oldwork
	oldwork="$(cat "$transaction/workdir" 2>/dev/null || true)"
	case "$oldwork" in /tmp/3x-ui-olcrtc.*) rm -rf -- "$oldwork" ;; esac
	rm -rf -- "$transaction"
}

recover_install() {
	local i failed=0
	[ -d "$transaction" ] || return 0
	if [ -f "$transaction/committed" ]; then cleanup_transaction; return 0; fi
	if [ ! -f "$transaction/ready" ]; then
		if [ -f "$transaction/active" ]; then systemctl start olcrtc-manager || return 1; fi
		cleanup_transaction
		return 0
	fi
	printf '3XUI_OLCRTC_RECOVERY=started\n'
	systemctl stop olcrtc-manager || { if systemctl is-active --quiet olcrtc-manager; then failed=1; fi; }
	# Disable the new unit while its file still exists. On a failed first
	# install there is no previous unit to restore.
	if [ ! -f "$transaction/enabled" ] && [ -f "$MANAGED_SERVICE_PATH" ]; then
		systemctl disable olcrtc-manager || failed=1
	fi
	managed_files
	for i in "${!files[@]}"; do
		if [ -f "$transaction/$i" ]; then
			cp -p -- "$transaction/$i" "${files[$i]}.restore" && mv -f -- "${files[$i]}.restore" "${files[$i]}" || failed=1
		else
			rm -f -- "${files[$i]}" || failed=1
		fi
	done
	systemctl daemon-reload || failed=1
	if [ -f "$transaction/enabled" ]; then
		systemctl enable olcrtc-manager || failed=1
	fi
	if [ -f "$transaction/active" ]; then
		systemctl start olcrtc-manager || failed=1
	fi
	[ "$failed" = 0 ] || { stage rollback; return 1; }
	rm -f -- "$MANAGED_BIN_DIR/olcrtc.new" "$MANAGED_BIN_DIR/olcrtc-manager.new" "$CONFIG_DIR/.3x-ui-engine-revision.new"
	cleanup_transaction
}

finish_install() {
	local result="$1"
	trap - EXIT INT TERM
	if [ "$result" != 0 ]; then
		recover_install || result=1
	fi
	rm -rf -- "$work"
	exit "$result"
}

snapshot_install() {
	local i
	mkdir -p -m 0700 "$CONFIG_DIR"
	# The previous invocation may have died during a deployment. Restore it
	# before building a new transaction. Never overwrite a recovery journal.
	recover_install
	rm -rf -- "$transaction"
	mkdir -m 0700 "$transaction"
	printf '%s\n' "$work" > "$transaction/workdir"
	if systemctl is-active --quiet olcrtc-manager; then touch "$transaction/active"; fi
	if systemctl is-enabled --quiet olcrtc-manager; then touch "$transaction/enabled"; fi
	if [ -f "$MANAGED_SERVICE_PATH" ]; then systemctl stop olcrtc-manager; fi
	managed_files
	for i in "${!files[@]}"; do
		if [ -e "${files[$i]}" ]; then cp -p -- "${files[$i]}" "$transaction/$i"; fi
	done
	# No managed file has changed before the complete snapshot exists.
	sync -f "$transaction"
	touch "$transaction/ready"
	sync -f "$transaction"
}

manager_ready() {
	local user pass auth
	user="$(manager_env_value OLCRTC_MANAGER_USER)"
	pass="$(manager_env_value OLCRTC_MANAGER_PASS)"
	[ -n "$user" ] && [ -n "$pass" ] || return 1
	auth="$(printf '%s' "$user:$pass" | base64 | tr -d '\n')"
	for _ in {1..15}; do
		if printf 'header = "Authorization: Basic %s"\n' "$auth" | curl --config - --fail --silent --max-time 2 --noproxy '*' "http://127.0.0.1:$PANEL_PORT/api/settings" -o /dev/null; then return 0; fi
		sleep 1
	done
	return 1
}

manager_env_value() {
	local value
	value="$(sed -n "s/^$1=//p" "$PANEL_ENV_PATH" | tail -n 1)"
	value="${value%\'}"
	value="${value#\'}"
	value="${value%\"}"
	printf '%s' "${value#\"}"
}

# Engine-only deployment requires the already reviewed Manager and patch.
# Never infer compatibility for an unknown or externally installed Manager.
# Only a currently active service is supported by this preliminary path.
# The caller owns the private workspace and existing recovery/EXIT trap.
deploy_engine_only() {
	local built="$1" previous manager engine patch
	previous="$(cat "$CONFIG_DIR/.3x-ui-revisions")"
	IFS='|' read -r manager engine patch <<< "$previous"
	[ "$manager" = "$PANEL_REF" ] && [ "$patch" = "$MANAGER_PATCH_VERSION" ] || return 1
	[[ "$engine" =~ ^[a-fA-F0-9]{40}$ ]] || return 1
	[ "$previous" = "$manager|$engine|$patch" ] || return 1
	[ -x "$MANAGED_BIN_DIR/olcrtc" ] && [ -x "$MANAGED_BIN_DIR/olcrtc-manager" ] || return 1
	[ -f "$CONFIG_PATH" ] && [ -f "$PANEL_ENV_PATH" ] && [ -f "$MANAGED_SERVICE_PATH" ] || return 1
	systemctl is-active --quiet olcrtc-manager
	"$built" --version | grep -F -e "olcrtc $OLCRTC_VERSION" -e "${OLCRTC_REF:0:12}"
	stage deploy
	snapshot_install
	[ -f "$transaction/active" ] || return 1
	install -m 0755 "$built" "$MANAGED_BIN_DIR/olcrtc.new"
	mv -f "$MANAGED_BIN_DIR/olcrtc.new" "$MANAGED_BIN_DIR/olcrtc"
	stage config
	write_engine_revision "$built"
	printf '%s|%s|%s\n' "$manager" "$OLCRTC_REF" "$patch" > "$CONFIG_DIR/.3x-ui-revisions"
	stage service
	systemctl start olcrtc-manager
	stage health
	manager_ready
	commit_install
}

commit_install() {
	sync -f "$MANAGED_BIN_DIR"
	sync -f "$(dirname "$MANAGED_SERVICE_PATH")"
	sync -f "$CONFIG_DIR"
	touch "$transaction/committed"
	sync -f "$transaction"
	cleanup_transaction
	stage complete
}

# Prefer the smaller update only when the installed Manager is current and
# the old engine has a matching artifact record. Legacy or incomplete
# installations keep the existing full-install path.
can_update_engine_only() {
	local previous manager engine patch record digest
	[ -f "$CONFIG_DIR/.3x-ui-revisions" ] || return 1
	[ -f "$CONFIG_DIR/.3x-ui-engine-revision" ] || return 1
	previous="$(cat "$CONFIG_DIR/.3x-ui-revisions")" || return 1
	IFS='|' read -r manager engine patch <<< "$previous"
	[ "$manager" = "$PANEL_REF" ] && [ "$patch" = "$MANAGER_PATCH_VERSION" ] || return 1
	[[ "$engine" =~ ^[a-fA-F0-9]{40}$ ]] || return 1
	[ "$engine" != "$OLCRTC_REF" ] && [ "$previous" = "$manager|$engine|$patch" ] || return 1
	[ -x "$MANAGED_BIN_DIR/olcrtc" ] && [ -x "$MANAGED_BIN_DIR/olcrtc-manager" ] || return 1
	[ -f "$CONFIG_PATH" ] && [ -f "$PANEL_ENV_PATH" ] && [ -f "$MANAGED_SERVICE_PATH" ] || return 1
	grep -Fq "ExecStart=$MANAGED_BIN_DIR/olcrtc-manager " "$MANAGED_SERVICE_PATH" || return 1
	record="$(cat "$CONFIG_DIR/.3x-ui-engine-revision")" || return 1
	digest="$(sha256sum "$MANAGED_BIN_DIR/olcrtc")" || return 1
	[ "$record" = "$engine|${digest%% *}" ] || return 1
	systemctl is-active --quiet olcrtc-manager
}

main() {
	need_root
	umask 077
	stage packages
	install_packages
	# Globals intentionally survive until the EXIT handler runs.
	work="$(mktemp -d /tmp/3x-ui-olcrtc.XXXXXX)"
	transaction="$CONFIG_DIR/.3x-ui-transaction"
	trap 'finish_install $?' EXIT
	trap 'exit 130' INT TERM
	recover_install
	local panel_src="$work/panel" olcrtc_src="$work/server-src"
	stage toolchain
	managed_toolchain
	stage sources
	managed_sources "$OLCRTC_REPO" "$OLCRTC_REF" "$olcrtc_src"
	if can_update_engine_only; then
		build_engine "$olcrtc_src" "$work/olcrtc"
		# Revalidate after the build. Do not retry with a full install after
		# a failed partial deployment; the EXIT trap owns recovery.
		can_update_engine_only
		deploy_engine_only "$work/olcrtc"
		return
	fi
	managed_sources "$PANEL_REPO" "$PANEL_REF" "$panel_src"
	git -C "$panel_src" apply --check "$MANAGER_PATCH_PATH"
	git -C "$panel_src" apply "$MANAGER_PATCH_PATH"
	cp "$MANAGER_SAFETY_PATH" "$panel_src/cmd/olcrtc-manager/panel_safety.go"
	build_engine "$olcrtc_src" "$work/olcrtc"
	test -f "$panel_src/cmd/olcrtc-manager/web/dist/index.html"
	stage dependencies-manager
	managed_dependencies "$panel_src"
	stage build-manager
	(cd "$panel_src" && CGO_ENABLED=0 go build -p "${GO_BUILD_P:-2}" -o "$work/olcrtc-manager" ./cmd/olcrtc-manager)
	stage deploy
	snapshot_install
	install -m 0755 "$work/olcrtc" "$MANAGED_BIN_DIR/olcrtc.new"
	install -m 0755 "$work/olcrtc-manager" "$MANAGED_BIN_DIR/olcrtc-manager.new"
	mv -f "$MANAGED_BIN_DIR/olcrtc.new" "$MANAGED_BIN_DIR/olcrtc"
	mv -f "$MANAGED_BIN_DIR/olcrtc-manager.new" "$MANAGED_BIN_DIR/olcrtc-manager"
	stage config
	write_config_if_missing
	write_panel_env_if_missing
	write_engine_revision "$work/olcrtc"
	printf '%s|%s|%s\n' "$PANEL_REF" "$OLCRTC_REF" "$MANAGER_PATCH_VERSION" > "$CONFIG_DIR/.3x-ui-revisions"
	stage service
	install_service
	stage health
	manager_ready
	# The health check is part of the transaction. Failed starts restore both
	# binaries, unit, clients, credentials, revision, active/enabled state.
	commit_install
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
	stage complete
}
