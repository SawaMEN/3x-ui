#!/bin/bash
set -euo pipefail

BIN="/usr/local/x-ui/bin/telemt"
VERSION_FILE="/etc/x-ui/telemt.version"
TMP_DIR=""
REPO="telemt/telemt"
CONFIG_DIR="$(dirname "$BIN")/mtproto"
SERVICE_CONFIG="/etc/x-ui/telemt.toml"
managed_configs=()
transaction_active=0
rollback_service_active=0
rollback_version=""
keep_backup=0
log() { echo "[telemt-update] $*"; }
cleanup() {
  if [[ -n "$TMP_DIR" && "$keep_backup" == 0 ]]; then rm -rf "$TMP_DIR"; fi
}
finish_update() {
  local result=$?
  trap - EXIT
  if (( transaction_active )); then
    rollback_update || log "Automatic recovery failed; backup retained in $TMP_DIR"
    result=1
  fi
  cleanup
  exit "$result"
}
trap finish_update EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

arch_name() {
  case "$(uname -m)" in
    x86_64|amd64) echo "x86_64" ;;
    aarch64|arm64) echo "aarch64" ;;
    *) echo "unsupported" ;;
  esac
}

get_latest_tag() {
  # GitHub redirects /latest to the official stable release tag.
  local base="https://github.com/${REPO}/releases" release_url tag
  release_url=$(curl -q -fsSIL --proto '=https' --proto-redir '=https' --retry 3 --connect-timeout 10 --max-time 30 \
    -o /dev/null -w '%{url_effective}' "$base/latest") || return 1
  [[ "$release_url" == "$base/tag/"* ]] || return 1
  tag=${release_url#"$base/tag/"}
  [[ "$tag" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+([+-][0-9A-Za-z.-]+)?$ ]] || return 1
  printf '%s\n' "$tag"
}

binary_version() {
  "$1" --version 2>/dev/null |
    sed -nE 's/^[^0-9]*v?([0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?).*$/\1/p' |
    sed -n '1p'
}

current_version() {
  if [[ -x "$BIN" ]]; then
    binary_version "$BIN"
    return
  fi
  if [[ -s "$VERSION_FILE" ]]; then tr -d '[:space:]' < "$VERSION_FILE"; fi
}

# Do not silently replace a newer installed build with the older latest
# stable release. A same-version legacy +3xui fork is still migrated to the
# official unmodified binary.
version_is_newer() {
  local installed="${1%%[+-]*}" latest="${2%%[+-]*}"
  installed="${installed#v}"; latest="${latest#v}"
  [[ "$installed" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ && "$latest" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || return 1
  local ia ib ic la lb lc
  IFS=. read -r ia ib ic <<< "$installed"
  IFS=. read -r la lb lc <<< "$latest"
  (( 10#$ia > 10#$la )) && return 0
  (( 10#$ia < 10#$la )) && return 1
  (( 10#$ib > 10#$lb )) && return 0
  (( 10#$ib < 10#$lb )) && return 1
  (( 10#$ic > 10#$lc ))
}

download_latest() {
  local arch="$1" tag="$2" version="$3"
  local asset="telemt-${arch}-linux-musl.tar.gz"
  local base="https://github.com/${REPO}/releases/download/${tag}"
  [[ -n "$TMP_DIR" ]] || TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/telemt-update.XXXXXX")
  mkdir -p "$TMP_DIR"
  curl -q -fsSL --proto '=https' --proto-redir '=https' --retry 5 --retry-all-errors --retry-delay 2 --connect-timeout 10 --max-time 180 -o "$TMP_DIR/$asset" "$base/$asset"
  curl -q -fsSL --proto '=https' --proto-redir '=https' --retry 5 --retry-all-errors --retry-delay 2 --connect-timeout 10 --max-time 60 -o "$TMP_DIR/$asset.sha256" "$base/$asset.sha256"
  # The upstream checksum file must authenticate the exact archive we use,
  # not an arbitrary pathname supplied by the checksum file.
  local checksum
  checksum="$(<"$TMP_DIR/$asset.sha256")"
  if [[ ! "$checksum" =~ ^([a-fA-F0-9]{64})[[:blank:]]+\*?([^[:space:]]+)$ || "${BASH_REMATCH[2]}" != "$asset" ]]; then
    echo "Invalid Telemt SHA256 sidecar" >&2
    return 1
  fi
  ( cd "$TMP_DIR"; printf '%s  %s\n' "${BASH_REMATCH[1]}" "$asset" | sha256sum -c - )
  [[ "$(tar -tzf "$TMP_DIR/$asset")" == "telemt" ]] || { echo "Unexpected official Telemt archive layout" >&2; return 1; }
  [[ "$(tar -tvzf "$TMP_DIR/$asset" telemt)" == -* ]] || { echo "Telemt archive entry must be a regular file" >&2; return 1; }
  tar -xOzf "$TMP_DIR/$asset" telemt > "$TMP_DIR/telemt"
  chmod 0755 "$TMP_DIR/telemt"
  [[ "$(binary_version "$TMP_DIR/telemt")" == "$version" ]] || { echo "Official Telemt binary version mismatch" >&2; return 1; }
}

install_latest() {
  local version="$1"
  # This function is used in an if condition, where Bash disables errexit.
  # Every mutation must therefore propagate its own failure explicitly.
  install -d -m 0755 -o root -g root "$(dirname "$BIN")" || return 1
  install -m 0755 -o root -g root "$TMP_DIR/telemt" "${BIN}.new" || return 1
  mv -f "${BIN}.new" "$BIN" || return 1
  printf '%s\n' "$version" > "${VERSION_FILE}.new" || return 1
  chown root:root "${VERSION_FILE}.new" || return 1
  chmod 0644 "${VERSION_FILE}.new" || return 1
  mv -f "${VERSION_FILE}.new" "$VERSION_FILE" || return 1
}

snapshot_inbound_sidecars() {
  managed_configs=()
  local config
  shopt -s nullglob
  for config in "$CONFIG_DIR"/telemt-*.toml; do
    managed_configs+=("$config")
  done
  shopt -u nullglob
}

# Re-read API credentials on each attempt: the panel allocates a new API port
# and token when it restarts a sidecar. Never place credentials in argv/logs.
inbound_has_version() {
  local config="$1" expected="$2" listen auth info actual
  [[ -r "$config" ]] || return 1
  listen="$(awk '/^\[server.api\]/{api=1;next} /^\[/{api=0} api && /^listen = /{gsub(/^listen = "|"$/, "");print;exit}' "$config")"
  auth="$(awk '/^\[server.api\]/{api=1;next} /^\[/{api=0} api && /^auth_header = /{gsub(/^auth_header = "|"$/, "");print;exit}' "$config")"
  [[ "$listen" =~ ^(127(\.[0-9]{1,3}){3}|\[::1\]):[0-9]{1,5}$ && "$auth" =~ ^Bearer\ [a-f0-9]+$ ]] || return 1
  info="$(printf 'header = "Authorization: %s"\n' "$auth" |
    curl -q --config - --noproxy '*' -fsS --connect-timeout 1 --max-time 2 "http://${listen}/v1/system/info" 2>/dev/null)" || return 1
  actual="$(sed -nE 's/.*"version"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/p' <<< "$info")"
  [[ "${actual#v}" == "${expected#v}" ]]
}

wait_for_inbound_sidecars() {
  local expected="$1" config pending attempt deadline=$((SECONDS + 45))
  (( ${#managed_configs[@]} > 0 )) || return 0
  for ((attempt=0; attempt<30; attempt++)); do
    pending=0
    for config in "${managed_configs[@]}"; do
      (( SECONDS < deadline )) || { log "MTProto recovery deadline exceeded"; return 1; }
      if ! inbound_has_version "$config" "$expected"; then pending=1; fi
    done
    (( pending )) || return 0
    sleep 1
  done
  log "Managed MTProto instances did not become healthy on Telemt $expected"
  return 1
}

recycle_inbound_sidecars() {
  # Panel-managed MTProto sidecars respawn using the newly installed binary.
  (( ${#managed_configs[@]} > 0 )) || return 0
  local pids=""
  # Match executable and subcommand fields, not a regex anywhere in argv.
  pids="$(ps -eo pid=,args= 2>/dev/null | awk -v bin="$BIN" -v dir="$CONFIG_DIR/telemt-" \
    '$2 == bin && $3 == "run" && index($4, dir) == 1 {print $1}')" || return 1
  [[ -n "$pids" ]] || return 0
  while read -r pid; do
    [[ "$pid" =~ ^[0-9]+$ ]] || continue
    kill -TERM "$pid" 2>/dev/null || true
  done <<< "$pids"
}

rollback_update() {
  # Do not interrupt recovery a second time or delete its only backup on error.
  trap '' HUP INT TERM
  transaction_active=0
  keep_backup=1
  log "Installation interrupted or failed; restoring previous Telemt"
  rm -f "${BIN}.new" "${VERSION_FILE}.new" || return 1
  if [[ -f "$TMP_DIR/previous-telemt" ]]; then
    cp -p "$TMP_DIR/previous-telemt" "${BIN}.new" || return 1
    mv -f "${BIN}.new" "$BIN" || return 1
  else
    rm -f "$BIN" || return 1
  fi
  if [[ -f "$TMP_DIR/previous-version" ]]; then
    cp -p "$TMP_DIR/previous-version" "${VERSION_FILE}.new" || return 1
    mv -f "${VERSION_FILE}.new" "$VERSION_FILE" || return 1
  else
    rm -f "$VERSION_FILE" || return 1
  fi
  if (( rollback_service_active )); then
    systemctl restart telemt.service || { log "Previous engine restored; service restart failed"; return 1; }
  fi
  recycle_inbound_sidecars || { log "Could not signal managed instances during recovery"; return 1; }
  if [[ -n "$rollback_version" ]] && ! wait_for_inbound_sidecars "$rollback_version"; then
    log "Previous binary restored, but some MTProto instances still need recovery"
    return 1
  fi
  keep_backup=0
}

main() {
  [[ "$EUID" -eq 0 ]] || { echo "must run as root" >&2; exit 1; }
  local mode="${1:-}" config_dir="${VERSION_FILE%/*}"
  case "$mode" in
    ""|--check|--update-only) ;;
    *) echo "usage: telemt-update.sh [--check|--update-only]" >&2; return 2 ;;
  esac
  if [[ "$mode" != "--check" ]]; then
    command -v flock >/dev/null 2>&1 || { echo "flock (util-linux) is required" >&2; exit 1; }
    [[ -d "$config_dir" ]] || install -d -m 0700 -o root -g root "$config_dir"
    # This directory is writable in the systemd updater sandbox and shared
    # with the panel's removal operation.
    umask 077
    exec 9>>"$config_dir/telemt-update.lock"
    flock -w 60 9 || { echo "another Telemt update is in progress" >&2; exit 1; }
  fi
  if [[ "$mode" == "--update-only" && ( ! -f "$BIN" || ! -x "$BIN" ) ]]; then
    log "Telemt is not installed; skipping automatic update."
    return 0
  fi
  local arch tag version current was_active=0
  arch="$(arch_name)"
  [[ "$arch" != "unsupported" ]] || { echo "unsupported CPU architecture" >&2; exit 1; }
  tag="$(get_latest_tag)"
  [[ "$tag" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "invalid official Telemt tag: $tag" >&2; exit 1; }
  version="${tag#v}"
  current="$(current_version || true)"
  if [[ "$mode" == "--check" ]]; then
    echo "current=${current:-unknown}"
    echo "latest=$version"
    if [[ "${current#v}" == "$version" ]] || version_is_newer "$current" "$version"; then
      exit 0
    fi
    exit 1
  fi
  if [[ -x "$BIN" ]] && { [[ "${current#v}" == "$version" ]] || version_is_newer "$current" "$version"; }; then
    log "Telemt ${current#v} is already installed (latest stable: $version)."
    exit 0
  fi
  log "updating Telemt ${current:-unknown} -> official $version"
  download_latest "$arch" "$tag" "$version"
  # All validations must complete before stopping a live service.
  snapshot_inbound_sidecars
  [[ ! -e "$BIN" ]] || cp -p "$BIN" "$TMP_DIR/previous-telemt"
  [[ ! -e "$VERSION_FILE" ]] || cp -p "$VERSION_FILE" "$TMP_DIR/previous-version"
  rollback_version="$current"
  # Arm recovery before stopping any service or replacing files.
  transaction_active=1
  if systemctl is-active --quiet telemt.service 2>/dev/null; then
    was_active=1
    rollback_service_active=1
    # Panel-managed WEB uses this service and a generated local control API.
    # Include it in readiness checks while retaining compatibility with old
    # standalone installations that never had an API configured.
    if [[ -r "$SERVICE_CONFIG" ]] &&
       grep -Eq '^auth_header = "Bearer [a-f0-9]{64}"$' "$SERVICE_CONFIG"; then
      managed_configs+=("$SERVICE_CONFIG")
    fi
    systemctl stop telemt.service
  fi
  local update_failed=0
  if ! install_latest "$version"; then
    update_failed=1
  elif (( was_active )) && ! systemctl start telemt.service; then
    update_failed=1
  else
    if ! recycle_inbound_sidecars || ! wait_for_inbound_sidecars "$version"; then update_failed=1; fi
  fi
  if (( update_failed )); then
    rollback_update || log "Automatic recovery failed; backup retained in $TMP_DIR"
    return 1
  fi
  # Keep an offline recovery copy after a successful upgrade as well.
  if [[ -f "$TMP_DIR/previous-telemt" ]]; then
    install -m 0755 "$TMP_DIR/previous-telemt" "${BIN}.previous.new"
    mv -f "${BIN}.previous.new" "${BIN}.previous"
    if [[ -f "$TMP_DIR/previous-version" ]]; then
      cp -p "$TMP_DIR/previous-version" "${VERSION_FILE}.previous"
    fi
  fi
  transaction_active=0
  log "Official Telemt $version installed."
}
main "$@"
