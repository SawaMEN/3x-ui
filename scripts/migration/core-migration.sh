#!/bin/bash
# Sourced by both release installers. Recovery snapshots are temporary on
# successful upgrades; failed and unverified snapshots remain for recovery.
# The caller owns its EXIT status/reporting trap and calls core_migration_exit.
core_migration_check_space() {
    local archive="$1" parent="${xui_folder%/*}" expanded available required snapshot=0 size folder
    # Count the decompressed stream, including tar headers, without extracting
    # another copy. pipefail catches truncated archives before the panel stops.
    expanded=$(set -o pipefail; gzip -dc -- "$archive" | wc -c) || return 1
    [[ "$expanded" =~ ^[[:space:]]*[0-9]+[[:space:]]*$ ]] || return 1
    for folder in "$xui_folder" "${XUI_DB_FOLDER:-/etc/x-ui}"; do
        [[ -d "$folder" ]] || continue
        size=$(du -sk -- "$folder" | awk '{print $1}') || return 1
        [[ "$size" =~ ^[0-9]+$ ]] || return 1
        snapshot=$((snapshot + size))
    done
    folder="${XUI_BIN_FOLDER:-$xui_folder/bin}"
    [[ "$folder" == /* ]] || folder="$xui_folder/$folder"
    if [[ -d "$folder" && ( "$folder" != "$xui_folder/bin" || -L "$folder" ) ]]; then
        size=$(du -skL -- "$folder" | awk '{print $1}') || return 1
        [[ "$size" =~ ^[0-9]+$ ]] || return 1
        snapshot=$((snapshot + size))
    fi
    available=$(df -Pk -- "$parent" | awk 'END {print $4}') || return 1
    [[ "$available" =~ ^[0-9]+$ ]] || return 1
    # Staging, installed release, offline snapshot, and 64 MiB for filesystem
    # overhead/runtime writes. Existing recovery copies remain intact on failure.
    required=$((2 * (expanded / 1024 + 1) + snapshot + 65536))
    if (( available < required )); then
        xui_update_error="Insufficient disk space for a safe upgrade: need ${required} KiB, available ${available} KiB on $parent. Installation was not changed."
        echo "$xui_update_error" >&2
        return 1
    fi
}

# Staging contains only an unpacked release, never user data or rollback
# state. A SIGKILL/OOM/power loss bypasses EXIT traps and can leave hundreds
# of MiB per attempt. Reclaim abandoned staging *under the upgrade lock*
# before the next disk-space check. Do not delete recovery snapshots.
core_migration_prune_stale_stages() {
    local parent="${xui_folder%/*}" old
    local -a age=(-mmin +60)
    [[ -n "${cm_lock:-}" && -d "$parent" && ! -L "$parent" ]] || return 0
    # At verified commit, no other updater owns the lock. Reclaim even recent
    # leftovers. Before a new update, keep a one-hour grace for diagnostics.
    [[ "${1:-}" != verified ]] || age=()
    while IFS= read -r -d '' old; do
        [[ -d "$old" && ! -L "$old" && "$old" != "${cm_stage:-}" ]] || continue
        echo "Removing abandoned release staging: $old"
        rm -rf -- "$old" || echo "Cannot remove abandoned release staging: $old" >&2
    done < <(find "$parent" -mindepth 1 -maxdepth 1 -type d -name '.x-ui-release.??????' "${age[@]}" -print0 2>/dev/null)
}

# Only the panel-owned temp downloads/helpers, not package caches, certificates
# or user configuration. Run with the exclusive update lock after verification.
core_migration_prune_stale_downloads() {
    local parent="${xui_folder%/*}" old
    [[ -n "${cm_lock:-}" && -d "$parent" && ! -L "$parent" ]] || return 0
    while IFS= read -r -d '' old; do
        [[ -f "$old" && ! -L "$old" && "$old" != "${xui_download_archive:-}" ]] || continue
        echo "Removing abandoned release download: $old"
        rm -f -- "$old" || echo "Cannot remove abandoned release download: $old" >&2
    done < <(find "$parent" -mindepth 1 -maxdepth 1 -type f \( -name '.x-ui-download.??????.tar.gz' -o -name '.x-ui-download.??????.tar.gz.sha256' -o -name '.core-migration.??????' \) -mmin +60 -print0 2>/dev/null)
}

# Arch keeps every downloaded package in /var/cache/pacman/pkg by default.
# Keep two versions for downgrades and run only after a verified panel upgrade.
# Avoid touching system caches on other distributions or when paccache is absent.
core_migration_prune_arch_package_cache() {
    [[ "${XUI_AUTO_CLEAN_PACKAGE_CACHE:-true}" != false ]] || return 0
    [[ "${release:-}" == arch || "${release:-}" == manjaro || "${release:-}" == endeavouros ]] || return 0
    [[ -d /var/cache/pacman/pkg && ! -L /var/cache/pacman/pkg ]] || return 0
    if ! command -v paccache >/dev/null 2>&1; then
        echo "Arch package cache cleanup skipped: paccache (pacman-contrib) is not installed."
        return 0
    fi
    echo "Pruning Arch package cache (keeping two versions of each package)."
    paccache -rk2 || echo "Arch package cache cleanup failed; panel update remains valid." >&2
}

core_migration_prune_snapshots() {
    local old marker=".x-ui-upgrade-verified"
    [[ -n "${cm_backup:-}" && -d "$cm_backup" ]] || return 0
    # The transaction is verified and rollback has been disarmed by the caller.
    # Never remove an unmarked/failed upgrade: it may be the only recovery copy.
    printf 'x-ui verified upgrade v1\n' > "$cm_backup/$marker" || return 1
    for old in "${xui_folder%/*}"/x-ui-upgrade.*; do
        [[ "$old" != "$cm_backup" && -d "$old" && ! -L "$old" ]] || continue
        [[ -f "$old/$marker" && ! -L "$old/$marker" ]] || continue
        [[ "$(cat "$old/$marker")" == 'x-ui verified upgrade v1' ]] || continue
        rm -rf -- "$old" || echo "Could not remove old verified snapshot: $old" >&2
    done
    # Keeping a full copy of every successful installation nearly doubles
    # the VPS disk usage. Once the new panel and core are confirmed running,
    # discard this transaction's large offline snapshot as well.
    rm -rf -- "$cm_backup" || return 1
    # Failed or unverified backups may be the only recovery path. Never prune
    # them automatically; only snapshots explicitly marked verified are removed.
}

# Compare executable identities, rather than panel versions or file timestamps.
# Failure to inspect either binary falls back to the normal validated upgrade.
# Choose the owner from the incoming package, never from an arbitrary filename.
core_migration_package_binary() {
    local marker="$1/owner-core"
    if [[ -e "$marker" || -L "$marker" ]]; then
        [[ -f "$marker" && ! -L "$marker" && "$(cat "$marker")" == vetroff ]] || return 1
        printf 'vetroff-core-linux-%s\n' "$(arch)"
    else
        printf 'hiddify-core-linux-%s\n' "$(arch)"
    fi
}
core_migration_core_version() {
    local binary="$1" output
    [[ -x "$binary" ]] && command -v timeout >/dev/null 2>&1 || return 1
    output=$(cd "$(dirname "$binary")" && timeout 15 "./$(basename "$binary")" version 2>/dev/null) || return 1
    [[ "$output" == 'hiddify-core version '* ]] || return 1
    printf '%s\n' "$output" | awk 'NR == 1 && $3 != "" {print $3}'
}

core_migration_select_core() {
    local current="${XUI_BIN_FOLDER:-$xui_folder/bin}" incoming="$cm_stage/x-ui/bin"
    local binary installed_version release_version asset
    binary=$(core_migration_package_binary "$incoming") || return 1
    if [[ "$binary" == vetroff-core-* ]]; then
        cm_core_tar_args=()
        cm_reuse_core=0
        return 0
    fi
    cm_core_tar_args=()
    cm_reuse_core=0
    [[ "$current" == /* ]] || current="$xui_folder/$current"
    installed_version=$(core_migration_core_version "$current/$binary") || return 0
    release_version=$(core_migration_core_version "$incoming/$binary") || return 0
    [[ -n "$installed_version" && "$installed_version" == "$release_version" ]] || return 0
    # Release rebuilds can share a version string while containing security
    # fixes or a different Cronet/target manifest. Reuse only byte-identical
    # assets; otherwise the verified release must replace the installed core.
    # Check presence as well, to avoid dropping a newly required library.
    for asset in "$binary" "$binary.sha256" libcronet.so libcronet.so.sha256 target.json; do
        if [[ -f "$incoming/$asset" ]]; then
            [[ -f "$current/$asset" ]] && cmp -s -- "$current/$asset" "$incoming/$asset" || return 0
        else
            [[ ! -e "$current/$asset" && ! -L "$current/$asset" ]] || return 0
        fi
    done
    # The same version must still satisfy this panel's runtime contract.
    # If not, use the already validated bundled build instead of blocking an update.
    if ! XUI_BIN_FOLDER="$current" "$cm_stage/x-ui/x-ui" core-migrate --check-binary; then
        echo "Installed core does not satisfy the new panel; using bundled core"
        return 0
    fi
    for asset in "$binary" "$binary.sha256" libcronet.so libcronet.so.sha256 target.json; do
        if [[ -f "$current/$asset" ]]; then
            cp -p -- "$current/$asset" "$incoming/$asset" || return 1
        else
            rm -f -- "$incoming/$asset" || return 1
        fi
        cm_core_tar_args+=("--exclude=x-ui/bin/$asset")
    done
    cm_reuse_core=1
    echo "Core $installed_version is already installed; keeping existing core and Naive library"
}

core_migration_restore_selected_core() {
    [[ "${cm_reuse_core:-0}" == 1 ]] || return 0
    local asset binary="hiddify-core-linux-$(arch)"
    mkdir -p "$xui_folder/bin" || return 1
    for asset in "$binary" "$binary.sha256" libcronet.so libcronet.so.sha256 target.json; do
        if [[ -f "$cm_stage/x-ui/bin/$asset" ]]; then
            if ! cmp -s -- "$cm_stage/x-ui/bin/$asset" "$xui_folder/bin/$asset"; then
                cp -p -- "$cm_stage/x-ui/bin/$asset" "$xui_folder/bin/$asset" || return 1
            fi
        else
            rm -f -- "$xui_folder/bin/$asset" || return 1
        fi
    done
}

core_migration_normalize_paths() {
    export XUI_MAIN_FOLDER="$xui_folder"
    export XUI_BIN_FOLDER="${XUI_BIN_FOLDER:-$xui_folder/bin}"
    export XUI_DB_FOLDER="${XUI_DB_FOLDER:-/etc/x-ui}"
    # The service runs from XUI_MAIN_FOLDER, but the downloader runs from its
    # parent. Resolve relative paths once, before preflight/snapshot commands.
    [[ "$XUI_BIN_FOLDER" == /* ]] || export XUI_BIN_FOLDER="$xui_folder/$XUI_BIN_FOLDER"
    [[ "$XUI_DB_FOLDER" == /* ]] || export XUI_DB_FOLDER="$xui_folder/$XUI_DB_FOLDER"
}

core_migration_prepare_archive() {
    local archive="$1"
    core_migration_normalize_paths
    cm_core_tar_args=()
    exec {cm_lock}>"${xui_folder%/*}/.x-ui-upgrade.lock" || return 1
    if ! flock -n "$cm_lock"; then
        echo "Another installation or update holds the x-ui upgrade lock; retry after it finishes." >&2
        exec {cm_lock}>&-
        unset cm_lock
        return 1
    fi
    # Crash leftovers may otherwise make the safe-space preflight fail.
    # Only one installer holding this lock may delete a previous staging dir.
    core_migration_prune_stale_stages
    core_migration_prune_stale_downloads
    core_migration_check_space "$archive" || return 1
    cm_stage=$(mktemp -d "${xui_folder%/*}/.x-ui-release.XXXXXX") || return 1
    chmod 0700 "$cm_stage" || return 1
    tar -xzf "$archive" -C "$cm_stage" || return 1
    cm_was_running=0
    cm_was_enabled=0
    cm_had_service=0
    if [[ "$release" == alpine ]]; then
        rc-service --exists x-ui >/dev/null 2>&1 && cm_had_service=1
        rc-service x-ui status >/dev/null 2>&1 && cm_was_running=1
        rc-update show default 2>/dev/null | grep -Eq '^[[:space:]]*x-ui[[:space:]]*\|' && cm_was_enabled=1
    else
        systemctl cat x-ui.service >/dev/null 2>&1 && cm_had_service=1
        systemctl is-active --quiet x-ui && cm_was_running=1
        systemctl is-enabled --quiet x-ui && cm_was_enabled=1
    fi
    local incoming="$cm_stage/x-ui/bin" binary current_binary
    binary=$(core_migration_package_binary "$incoming") || return 1
    current_binary=$(core_migration_package_binary "$XUI_BIN_FOLDER") || return 1
    if [[ -e "$xui_folder/.vetroff-rollback" ]]; then
        echo "Experimental VetrOFF activation has a recovery snapshot; roll it back before upgrading." >&2
        return 1
    fi
    if [[ "$current_binary" == vetroff-core-* && "$binary" != vetroff-core-* ]]; then
        echo "Refusing downgrade from VetrOFF-Core to a legacy owner archive" >&2
        return 1
    fi
    if [[ "$binary" == vetroff-core-* ]]; then
        [[ "${XUI_OWNER_CORE:-vetroff}" == vetroff ]] || { echo "Remove conflicting XUI_OWNER_CORE override" >&2; return 1; }
        [[ -s "$incoming/vetroff-release.json" && -s "$incoming/libcronet.so" ]] || return 1
        (cd "$incoming" && sha256sum -c "$binary.sha256" && sha256sum -c libcronet.so.sha256) || return 1
    fi
    [[ -x "$cm_stage/x-ui/x-ui" && -s "$incoming/$binary" ]] || return 1
    XUI_OWNER_CORE= XUI_BIN_FOLDER="$incoming" "$cm_stage/x-ui/x-ui" core-migrate --check-binary || return 1
    core_migration_select_core
}
core_migration_begin() {
    [[ -n "${cm_stage:-}" && -d "$xui_folder" ]] || return 1
    export XUI_MAIN_FOLDER="$xui_folder"
    export XUI_BIN_FOLDER="${XUI_BIN_FOLDER:-$xui_folder/bin}"
    [[ "$XUI_BIN_FOLDER" == /* ]] || export XUI_BIN_FOLDER="$xui_folder/$XUI_BIN_FOLDER"
    cm_stopped=1
    cm_backup=$(mktemp -d "${xui_folder%/*}/x-ui-upgrade.XXXXXX") || return 1
    chmod 0700 "$cm_backup" || return 1
    # Do not let two installers snapshot/remove the same stopped installation.
    cp -a "$xui_folder" "$cm_backup/installation" || return 1
    # Preserve configured binaries outside the installation snapshot too.
    if [[ "$XUI_BIN_FOLDER" != "$xui_folder/bin" || -L "$XUI_BIN_FOLDER" ]]; then
        cp -aH "$XUI_BIN_FOLDER" "$cm_backup/managed-bin" || return 1
    fi
    if [[ -L "$xui_folder/bin" ]]; then
        cm_original_bin_target=$(readlink -f "$xui_folder/bin") || return 1
    fi
    mkdir "$cm_backup/host-files" || return 1
    core_migration_host_paths
    local i
    for i in "${!cm_host_paths[@]}"; do
        if [[ -e "${cm_host_paths[$i]}" ]]; then
            cp -a "${cm_host_paths[$i]}" "$cm_backup/host-files/$i" || return 1
        fi
    done
    local target_args=()
    if [[ -f "$cm_stage/x-ui/bin/owner-core" ]]; then
        target_args=(--target-bin-dir "$cm_stage/x-ui/bin")
    fi
    "$cm_stage/x-ui/x-ui" core-migrate --backup-only --backup-dir "$cm_backup/data" "${target_args[@]}" || return 1
    cm_active=1
    echo "Offline installation snapshot: $cm_backup"
}
core_migration_apply() {
    [[ "${cm_active:-0}" == 1 ]] || return 0
    core_migration_install_managed_bin || return 1
    core_migration_restore_custom_bin_files || return 1
    "$xui_folder/x-ui" core-migrate --backup-dir "$cm_backup/data"
}

core_migration_restore_custom_bin_files() {
    local source="$cm_backup/installation/bin" asset rel
    # For an external bin/ symlink, the original target is already preserved
    # and handled by core_migration_install_managed_bin.
    [[ -d "$source" && ! -L "$source" ]] || return 0
    while IFS= read -r -d '' asset; do
        rel="${asset#"$source"/}"
        case "$rel" in
            config.json | mtg-linux-* | mtproto | mtproto/* | tuic | tuic/* | mieru | mieru/* | \
            hiddify-core-linux-* | vetroff-core-linux-* | owner-core | vetroff-release.json | target.json | SHA256SUMS | \
            telemt | telemt-* | README.md | LICENSE) continue ;;
        esac
        # Standalone cores and their generated configurations are selected by
        # persisted DB settings. Never let a bundled release silently replace
        # the operator's chosen installed engine (or its validated config).
        case "$rel" in
            xray-linux-* | sing-box-upstream-linux-* | xray.json | sing-box-upstream.json)
                mkdir -p "$xui_folder/bin/$(dirname "$rel")" || return 1
                cp -a -- "$asset" "$xui_folder/bin/$rel" || return 1
                continue ;;
        esac
        # The release's updated managed binaries and geodata win otherwise.
        [[ -e "$xui_folder/bin/$rel" || -L "$xui_folder/bin/$rel" ]] && continue
        mkdir -p "$xui_folder/bin/$(dirname "$rel")" || return 1
        cp -a -- "$asset" "$xui_folder/bin/$rel" || return 1
    done < <(find "$source" \( -type f -o -type l \) -print0)
}
# Keep an identical selected executable/library in place in external bin dirs.
core_migration_copy_managed_assets() {
    local source="$1" destination="$2" asset name
    for asset in "$source"/* "$source"/.[!.]* "$source"/..?*; do
        [[ -e "$asset" || -L "$asset" ]] || continue
        name="${asset##*/}"
        case "$name" in
            xray-linux-* | sing-box-upstream-linux-* | xray.json | sing-box-upstream.json)
                # External managed-bin locations must retain installed
                # standalone engines even if future releases ship those names.
                [[ -e "$destination/$name" || -L "$destination/$name" ]] && continue ;;
        esac
        if [[ "${cm_reuse_core:-0}" == 1 ]]; then
            case "$name" in
                hiddify-core-linux-* | libcronet.so | libcronet.so.sha256 | target.json)
                    cmp -s -- "$asset" "$destination/$name" && continue ;;
            esac
        fi
        cp -a -- "$asset" "$destination/" || return 1
    done
}

core_migration_install_managed_bin() {
    # Releases extract into installation/bin; a configured external directory
    # must receive the same binaries and databases before the migration trial.
    export XUI_MAIN_FOLDER="$xui_folder"
    export XUI_BIN_FOLDER="${XUI_BIN_FOLDER:-$xui_folder/bin}"
    [[ "$XUI_BIN_FOLDER" == /* ]] || export XUI_BIN_FOLDER="$xui_folder/$XUI_BIN_FOLDER"
    if [[ -n "${cm_backup:-}" && -L "$cm_backup/installation/bin" && "$XUI_BIN_FOLDER" == "$xui_folder/bin" ]]; then
        # The installer extracts a real bin directory. Restore the configured
        # link before deploying the release into its original target.
        if [[ ! -L "$xui_folder/bin" ]]; then
            # Relative links in the snapshot resolve from a different parent.
            # Copy to the original resolved target before restoring the link.
            [[ -n "${cm_original_bin_target:-}" ]] || return 1
            mkdir -p "$cm_original_bin_target" || return 1
            core_migration_copy_managed_assets "$xui_folder/bin" "$cm_original_bin_target" || return 1
            rm -rf -- "${xui_folder:?}/bin" || return 1
            cp -a "$cm_backup/installation/bin" "$xui_folder/bin" || return 1
        fi
    fi
    if [[ "$XUI_BIN_FOLDER" == "$xui_folder/bin" && ! -L "$XUI_BIN_FOLDER" ]]; then return 0; fi
    mkdir -p "$XUI_BIN_FOLDER" || return 1
    core_migration_copy_managed_assets "$cm_stage/x-ui/bin" "$XUI_BIN_FOLDER" || return 1
    local binary
    binary=$(core_migration_package_binary "$cm_stage/x-ui/bin") || return 1
    chmod +x "$XUI_BIN_FOLDER/$binary" || return 1
}
core_migration_commit() {
    "$xui_folder/x-ui" core-migrate --verify-running || return 1
    core_migration_resume_gateway || return 1
    if [[ "${cm_had_service:-1}" == 1 && "${cm_was_enabled:-0}" == 0 ]]; then
        if [[ "$release" == alpine ]]; then rc-update del x-ui || return 1; else systemctl disable x-ui || return 1; fi
    fi
    # Standalone Xray and sing-box are panel-managed choices. Retain their
    # binaries/configs across upgrades alongside the verified bundled kernel.
    cm_active=0
    cm_stopped=0
    [[ -z "${cm_stage:-}" ]] || rm -rf -- "$cm_stage"
    # Cleanup is after verification and disarming rollback. A cleanup error
    # cannot turn a healthy release into an attempted rollback without staging.
    core_migration_prune_snapshots || echo "Could not remove verified recovery snapshot: $cm_backup" >&2
    core_migration_prune_stale_stages verified
    core_migration_prune_stale_downloads
    core_migration_prune_arch_package_cache
    echo "Upgrade committed; verified recovery snapshot and abandoned update files cleaned"
}
core_migration_exit() {
    local status=0
    core_migration_finish "$1" || status=$?
    # A supervised panel can inherit this descriptor. Unlock explicitly so it
    # cannot keep blocking later upgrades after the installer exits.
    if [[ -n "${cm_lock:-}" ]]; then
        flock -u "$cm_lock" || status=1
        exec {cm_lock}>&-
        unset cm_lock
    fi
    return "$status"
}

core_migration_finish() {
    local code="$1" incomplete=0
    [[ "${cm_active:-0}" != 1 || "$code" != 0 ]] || incomplete=1
    if [[ "${cm_active:-0}" == 1 ]]; then
        echo "Upgrade failed; restoring offline snapshot: $cm_backup" >&2
        if [[ "${release}" == alpine ]]; then
            # OpenRC returns failure when stopping an already crashed/stopped
            # service. That is exactly when rollback is needed most.
            if rc-service x-ui status >/dev/null 2>&1; then
                rc-service x-ui stop || return 1
            fi
        else
            # Repair can begin with files present and no registered service.
            # A missing unit is already stopped; other stop failures are fatal.
            local load_state
            systemctl daemon-reload || return 1
            load_state=$(systemctl show x-ui.service -p LoadState --value) || return 1
            [[ "$load_state" == "not-found" ]] || systemctl stop x-ui || return 1
        fi
        if ! "$cm_stage/x-ui/x-ui" core-migrate --restore --backup-dir "$cm_backup/data"; then
            echo "Automatic rollback failed. Keep x-ui stopped and recover from $cm_backup." >&2
            return 1
        fi
        # Do not lose the failed installation; it can be inspected separately.
        if [[ -d "$xui_folder" ]]; then mv "$xui_folder" "$cm_backup/failed-installation" || return 1; fi
        cp -a "$cm_backup/installation" "$xui_folder" || return 1
        if [[ -d "$cm_backup/managed-bin" ]]; then
            mkdir -p "$XUI_BIN_FOLDER" || return 1
            # Remove assets first introduced by this release as well as restore
            # overwritten files. Keep unrelated custom files intact.
            local asset rel
            while IFS= read -r -d '' asset; do
                rel="${asset#"$cm_stage/x-ui/bin/"}"
                if [[ ! -e "$cm_backup/managed-bin/$rel" && ! -L "$cm_backup/managed-bin/$rel" ]]; then
                    rm -f -- "$XUI_BIN_FOLDER/$rel" || return 1
                fi
            done < <(find "$cm_stage/x-ui/bin" \( -type f -o -type l \) -print0)
            cp -a "$cm_backup/managed-bin/." "$XUI_BIN_FOLDER/" || return 1
        fi
        local i
        for i in "${!cm_host_paths[@]}"; do
            if [[ -e "$cm_backup/host-files/$i" ]]; then
                cp -a "$cm_backup/host-files/$i" "${cm_host_paths[$i]}" || return 1
            else
                rm -f -- "${cm_host_paths[$i]}" || return 1
            fi
        done
        if [[ "${release}" == alpine ]]; then
            if [[ "${cm_was_enabled:-0}" == 1 ]]; then rc-update add x-ui || return 1; else rc-update del x-ui || return 1; fi
            [[ "${cm_was_running:-0}" == 0 ]] || rc-service x-ui start || return 1
        else
            systemctl daemon-reload || return 1
            load_state=$(systemctl show x-ui.service -p LoadState --value) || return 1
            if [[ "$load_state" != "not-found" ]]; then
                if [[ "${cm_was_enabled:-0}" == 1 ]]; then systemctl enable x-ui || return 1; else systemctl disable x-ui || return 1; fi
            fi
            [[ "${cm_was_running:-0}" == 0 ]] || systemctl start x-ui || return 1
        fi
        if [[ "${cm_was_running:-0}" == 1 ]]; then core_migration_resume_gateway || return 1; fi
        cm_active=0
        cm_stopped=0
    elif [[ "${cm_stopped:-0}" == 1 ]]; then
        if [[ "${cm_was_running:-0}" == 1 ]]; then
            if [[ "$release" == alpine ]]; then rc-service x-ui start || return 1; else systemctl start x-ui || return 1; fi
        fi
        cm_stopped=0
    fi
    [[ -z "${cm_stage:-}" ]] || rm -rf -- "$cm_stage"
    [[ "$incomplete" == 0 ]]
}

core_migration_host_paths() {
    cm_host_paths=("/usr/bin/x-ui" "/etc/init.d/x-ui" "${xui_service}/x-ui.service"
        "${xui_service}/telemt.service" "${xui_service}/telemt-meko-fix.service"
        "${xui_service}/telemt-update.service" "${xui_service}/telemt-update.timer")
}

core_migration_resume_gateway() {
    # Restore interception only after the panel owns its listeners; the persisted
    # script checks ownership comments, routing and both TCP/UDP readiness.
    if [[ -f /etc/x-ui/gateway.env ]] && grep -qx 'NETWORK_ENABLED=1' /etc/x-ui/gateway.env; then
        [[ -s /usr/local/sbin/xui-gateway-firewall-restore ]] || return 1
        bash /usr/local/sbin/xui-gateway-firewall-restore routing || return 1
        bash /usr/local/sbin/xui-gateway-firewall-restore firewall || return 1
    fi
}

