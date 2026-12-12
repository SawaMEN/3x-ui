#!/bin/bash

red='\033[0;31m'
green='\033[0;32m'
blue='\033[0;34m'
yellow='\033[0;33m'
plain='\033[0m'

xui_folder="${XUI_MAIN_FOLDER:=/usr/local/x-ui}"
xui_service="${XUI_SERVICE:=/etc/systemd/system}"

# Don't edit this config
b_source="${BASH_SOURCE[0]}"
while [ -h "$b_source" ]; do
    b_dir="$(cd -P "$(dirname "$b_source")" > /dev/null 2>&1 && pwd || pwd -P)"
    b_source="$(readlink "$b_source")"
    [[ $b_source != /* ]] && b_source="$b_dir/$b_source"
done
cur_dir="$(cd -P "$(dirname "$b_source")" > /dev/null 2>&1 && pwd || pwd -P)"
script_name=$(basename "$0")

# Check command exist function
_command_exists() {
    type "$1" &> /dev/null
}

# Fail, log and exit script function
_fail() {
    local msg=${1}
    # Preserve a precise preflight diagnostic (disk sizes, paths) even if the
    # caller adds a more general error describing which phase failed.
    if [[ -n "${xui_update_error:-}" && "${xui_update_error}" != "$msg" ]]; then
        msg="${xui_update_error}. ${msg}"
    fi
    xui_update_error="${msg}"
    echo -e "${red}${msg}${plain}"
    exit 2
}

# Records this run's outcome for the panel's web updater to poll, since it
# launches this script detached and has no other way to learn whether it
# finished. Written to a fixed path outside XUI_MAIN_FOLDER so it survives
# the update regardless of what happens to that folder. The EXIT trap below
# covers every exit path in this file, including the bare `exit 1`/`exit 2`
# calls that don't go through _fail.
xui_update_run_id="${XUI_UPDATE_RUN_ID:-0}"
[[ "${xui_update_run_id}" =~ ^[0-9]+$ ]] || xui_update_run_id="0"
xui_update_status_file="${XUI_UPDATE_STATUS_FILE:-/etc/x-ui/update-status.json}"
xui_update_log_file="/var/log/x-ui/update.log"
xui_update_error=""
if [[ "${XUI_UPDATE_RUN_ID:-0}" != "0" ]]; then
    mkdir -p "$(dirname "${xui_update_log_file}")" > /dev/null 2>&1 || true
    # This log was previously append-only and grew on every web update.
    # Retain recent diagnostics, but cap a successful history to a few MiB.
    if [[ -f "${xui_update_log_file}" && ! -L "${xui_update_log_file}" ]]; then
        xui_log_bytes=$(wc -c < "${xui_update_log_file}" 2> /dev/null) || xui_log_bytes=0
        if [[ "${xui_log_bytes}" =~ ^[[:space:]]*[0-9]+[[:space:]]*$ ]] && (( xui_log_bytes > 12582912 )); then
            if tail -c 6291456 "${xui_update_log_file}" > "${xui_update_log_file}.trim.$"; then
                mv -f "${xui_update_log_file}.trim.$" "${xui_update_log_file}" || true
            fi
            rm -f "${xui_update_log_file}.trim.$"
        fi
    fi
    exec >>"${xui_update_log_file}" 2>&1
fi

_write_update_status() {
    # Only detached web updates have a tracking run ID. A console update
    # (runId=0) must not overwrite a running web update's status, including
    # on errors such as "Another panel update is in progress".
    [[ "${xui_update_run_id:-0}" != 0 ]] || return 0
    local state="$1"
    local exit_code="$2"
    local message="${3:-}"
    message=$(printf '%s' "${message}" | tr '\r\n' '  ' | sed 's/\\/\\\\/g; s/"/\\"/g')
    local status_dir
    status_dir="$(dirname "${xui_update_status_file}")"
    mkdir -p "${status_dir}" > /dev/null 2>&1
    local log_dir
    log_dir="$(dirname "${xui_update_log_file}")"
    mkdir -p "${log_dir}" > /dev/null 2>&1
    local tmp_file="${xui_update_status_file}.tmp.$$"
    printf '{"runId":"%s","state":"%s","exitCode":%s,"message":"%s","logFile":"%s","finishedAt":%s}\n' \
        "${xui_update_run_id}" "${state}" "${exit_code}" "${message}" "${xui_update_log_file}" "$(date +%s)" > "${tmp_file}" 2> /dev/null
    mv -f "${tmp_file}" "${xui_update_status_file}" > /dev/null 2>&1
}
_report_update_exit() {
    local code=$?
    if declare -F core_migration_exit >/dev/null; then
        if ! core_migration_exit "$code"; then
            [[ "$code" -ne 0 ]] || code=1
            xui_update_error="${xui_update_error:-upgrade rollback failed; inspect retained snapshot}"
        fi
    fi
    # The archive is outside the staging directory; preflight/rollback errors
    # used to leave this large download behind even after staging was cleaned.
    if [[ -n "${xui_download_archive:-}" ]]; then
        rm -f -- "$xui_download_archive" "${xui_download_archive}.sha256"
    fi
    # This lock is held while the archive is being downloaded. Release it on
    # every normal error path, even if the migration helper was never loaded.
    if [[ -n "${xui_download_lock_fd:-}" ]]; then
        flock -u "$xui_download_lock_fd" 2>/dev/null || true
        exec {xui_download_lock_fd}>&-
        unset xui_download_lock_fd
    fi
    if [[ "${code}" -eq 0 ]]; then
        _write_update_status "success" "0" ""
    else
        _write_update_status "failed" "${code}" "${xui_update_error:-update script exited with code ${code}}"
    fi
    exit "$code"
}
trap _report_update_exit EXIT
trap 'exit 143' TERM
trap 'exit 130' INT

# check root
[[ $EUID -ne 0 ]] && _fail "FATAL ERROR: Please run this script with root privilege."

if _command_exists curl; then
    curl_bin="$(command -v curl)"
else
    _fail "ERROR: Command 'curl' not found."
fi

# Check OS and set release variable
if [[ -f /etc/os-release ]]; then
    source /etc/os-release
    release=$ID
elif [[ -f /usr/lib/os-release ]]; then
    source /usr/lib/os-release
    release=$ID
else
    _fail "Failed to check the system OS, please contact the author!"
fi
echo "The OS release is: $release"

arch() {
    case "$(uname -m)" in
        x86_64 | x64 | amd64) echo 'amd64' ;;
        armv8* | arm64 | aarch64) echo 'arm64' ;;
        *) echo "Unsupported CPU architecture: $(uname -m)" >&2; return 1 ;;
    esac
}
machine_arch=$(arch) || exit 1
echo "Arch: ${machine_arch}"

# Simple helpers
is_ipv4() {
    [[ "$1" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] && return 0 || return 1
}
is_ipv6() {
    [[ "$1" =~ : ]] && return 0 || return 1
}
is_ip() {
    is_ipv4 "$1" || is_ipv6 "$1"
}
is_domain() {
    [[ "$1" =~ ^([A-Za-z0-9](-*[A-Za-z0-9])*\.)+(xn--[a-z0-9]{2,}|[A-Za-z]{2,})$ ]] && return 0 || return 1
}

# acme.sh's standalone server binds IPv4 by default; --listen-v6 makes it
# v6-only, which breaks HTTP-01 validation when the domain's A record points
# at this host's IPv4 (#4994). Only force IPv6 when the host has no global
# IPv4 address at all.
acme_listen_flag() {
    if ip -4 addr show scope global 2> /dev/null | grep -q "inet "; then
        echo ""
    else
        echo "--listen-v6"
    fi
}

# Port helpers
is_port_in_use() {
    local port="$1"
    if command -v ss > /dev/null 2>&1; then
        ss -ltn 2> /dev/null | awk -v p=":${port}$" '$4 ~ p {found=1; exit} END {exit !found}'
        return
    fi
    if command -v netstat > /dev/null 2>&1; then
        netstat -lnt 2> /dev/null | awk -v p=":${port}$" '$4 ~ p {found=1; exit} END {exit !found}'
        return
    fi
    if command -v lsof > /dev/null 2>&1; then
        lsof -nP -iTCP:"${port}" -sTCP:LISTEN > /dev/null 2>&1 && return 0
    fi
    return 1
}

gen_random_string() {
    local length="$1"
    openssl rand -base64 $((length * 2)) \
        | tr -dc 'a-zA-Z0-9' \
        | head -c "$length"
}

xui_env_file_path() {
    case "${release}" in
        ubuntu | debian | armbian)
            echo "/etc/default/x-ui"
            ;;
        arch | manjaro | parch | alpine)
            echo "/etc/conf.d/x-ui"
            ;;
        *)
            echo "/etc/sysconfig/x-ui"
            ;;
    esac
}

load_xui_env() {
    local env_file key had_allexport=0 env_status=0
    local -a saved_keys=() saved_values=()
    # Match the panel CLI: values explicitly supplied by the caller win over
    # the service EnvironmentFile (including web update channel and paths).
    while IFS= read -r key; do
        [[ "$key" == XUI_* ]] || continue
        saved_keys+=("$key")
        saved_values+=("${!key}")
    done < <(compgen -e)
    [[ "$-" != *a* ]] || had_allexport=1
    env_file="$(xui_env_file_path)"
    if [[ -r "$env_file" ]]; then
        set -a
        # shellcheck disable=SC1090
        source "$env_file" || env_status=$?
        [[ "$had_allexport" == 1 ]] || set +a
    fi
    local i
    for i in "${!saved_keys[@]}"; do
        export "${saved_keys[$i]}=${saved_values[$i]}"
    done
    return "$env_status"
}

install_acme() {
    echo -e "${green}Installing acme.sh for SSL certificate management...${plain}"
    cd ~ || return 1
    curl -s https://get.acme.sh | sh > /dev/null 2>&1
    if [ $? -ne 0 ]; then
        echo -e "${red}Failed to install acme.sh${plain}"
        return 1
    else
        echo -e "${green}acme.sh installed successfully${plain}"
    fi
    return 0
}

setup_ssl_certificate() {
    local domain="$1"
    local server_ip="$2"
    local existing_port="$3"
    local existing_webBasePath="$4"

    echo -e "${green}Setting up SSL certificate...${plain}"

    # Check if acme.sh is installed
    if ! command -v ~/.acme.sh/acme.sh &> /dev/null; then
        install_acme
        if [ $? -ne 0 ]; then
            echo -e "${yellow}Failed to install acme.sh, skipping SSL setup${plain}"
            return 1
        fi
    fi

    # Create certificate directory
    local certPath="/root/cert/${domain}"
    mkdir -p "$certPath"

    # Issue certificate
    echo -e "${green}Issuing SSL certificate for ${domain}...${plain}"
    echo -e "${yellow}Note: Port 80 must be open and accessible from the internet${plain}"

    ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt --force > /dev/null 2>&1
    local listen_flag
    listen_flag=$(acme_listen_flag)
    ~/.acme.sh/acme.sh --issue -d "${domain}" ${listen_flag:+"$listen_flag"} --standalone --httpport 80 --force

    if [ $? -ne 0 ]; then
        echo -e "${yellow}Failed to issue certificate for ${domain}${plain}"
        echo -e "${yellow}Please ensure port 80 is open and try again later with: x-ui${plain}"
        rm -rf ~/.acme.sh/"${domain}" 2> /dev/null
        rm -rf "$certPath" 2> /dev/null
        return 1
    fi

    # Install certificate
    ~/.acme.sh/acme.sh --installcert --force -d "${domain}" \
        --key-file /root/cert/"${domain}"/privkey.pem \
        --fullchain-file /root/cert/"${domain}"/fullchain.pem \
        --reloadcmd "systemctl restart x-ui" > /dev/null 2>&1

    if [ $? -ne 0 ]; then
        echo -e "${yellow}Failed to install certificate${plain}"
        return 1
    fi

    # Enable auto-renew
    ~/.acme.sh/acme.sh --upgrade --auto-upgrade > /dev/null 2>&1
    chmod 600 "$certPath"/privkey.pem 2> /dev/null
    chmod 644 "$certPath"/fullchain.pem 2> /dev/null

    # Set certificate for panel
    local webCertFile="/root/cert/${domain}/fullchain.pem"
    local webKeyFile="/root/cert/${domain}/privkey.pem"

    if [[ -f "$webCertFile" && -f "$webKeyFile" ]]; then
        "${xui_folder}"/x-ui cert -webCert "$webCertFile" -webCertKey "$webKeyFile" > /dev/null 2>&1
        echo -e "${green}SSL certificate installed and configured successfully!${plain}"
        return 0
    else
        echo -e "${yellow}Certificate files not found${plain}"
        return 1
    fi
}

# Issue Let's Encrypt IP certificate with shortlived profile (~6 days validity)
# Requires acme.sh and port 80 open for HTTP-01 challenge
setup_ip_certificate() {
    local ipv4="$1"
    local ipv6="$2" # optional

    echo -e "${green}Setting up Let's Encrypt IP certificate (shortlived profile)...${plain}"
    echo -e "${yellow}Note: IP certificates are valid for ~6 days and will auto-renew.${plain}"
    echo -e "${yellow}Default listener is port 80. If you choose another port, ensure external port 80 forwards to it.${plain}"

    # Check for acme.sh
    if ! command -v ~/.acme.sh/acme.sh &> /dev/null; then
        install_acme
        if [ $? -ne 0 ]; then
            echo -e "${red}Failed to install acme.sh${plain}"
            return 1
        fi
    fi

    # Validate IP address
    if [[ -z "$ipv4" ]]; then
        echo -e "${red}IPv4 address is required${plain}"
        return 1
    fi

    if ! is_ipv4 "$ipv4"; then
        echo -e "${red}Invalid IPv4 address: $ipv4${plain}"
        return 1
    fi

    # Create certificate directory
    local certDir="/root/cert/ip"
    mkdir -p "$certDir"

    # Build domain arguments
    local domain_args=(-d "${ipv4}")
    if [[ -n "$ipv6" ]] && is_ipv6 "$ipv6"; then
        domain_args+=(-d "${ipv6}")
        echo -e "${green}Including IPv6 address: ${ipv6}${plain}"
    fi

    # Set reload command for auto-renewal (add || true so it doesn't fail if service stopped)
    local reloadCmd="systemctl restart x-ui 2>/dev/null || rc-service x-ui restart 2>/dev/null || true"

    # Choose port for HTTP-01 listener (default 80, prompt override)
    local WebPort=""
    read -rp "Port to use for ACME HTTP-01 listener (default 80): " WebPort
    WebPort="${WebPort:-80}"
    if ! [[ "${WebPort}" =~ ^[0-9]+$ ]] || ((WebPort < 1 || WebPort > 65535)); then
        echo -e "${red}Invalid port provided. Falling back to 80.${plain}"
        WebPort=80
    fi
    echo -e "${green}Using port ${WebPort} for standalone validation.${plain}"
    if [[ "${WebPort}" -ne 80 ]]; then
        echo -e "${yellow}Reminder: Let's Encrypt still connects on port 80; forward external port 80 to ${WebPort}.${plain}"
    fi

    # Ensure chosen port is available
    while true; do
        if is_port_in_use "${WebPort}"; then
            echo -e "${yellow}Port ${WebPort} is currently in use.${plain}"

            local alt_port=""
            read -rp "Enter another port for acme.sh standalone listener (leave empty to abort): " alt_port
            alt_port="${alt_port// /}"
            if [[ -z "${alt_port}" ]]; then
                echo -e "${red}Port ${WebPort} is busy; cannot proceed.${plain}"
                return 1
            fi
            if ! [[ "${alt_port}" =~ ^[0-9]+$ ]] || ((alt_port < 1 || alt_port > 65535)); then
                echo -e "${red}Invalid port provided.${plain}"
                return 1
            fi
            WebPort="${alt_port}"
            continue
        else
            echo -e "${green}Port ${WebPort} is free and ready for standalone validation.${plain}"
            break
        fi
    done

    # Issue certificate with shortlived profile
    echo -e "${green}Issuing IP certificate for ${ipv4}...${plain}"
    ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt --force > /dev/null 2>&1

    ~/.acme.sh/acme.sh --issue \
        "${domain_args[@]}" \
        --standalone \
        --server letsencrypt \
        --certificate-profile shortlived \
        --days 6 \
        --httpport "${WebPort}" \
        --force

    if [ $? -ne 0 ]; then
        echo -e "${red}Failed to issue IP certificate${plain}"
        echo -e "${yellow}Please ensure port ${WebPort} is reachable (or forwarded from external port 80)${plain}"
        # Cleanup acme.sh data for both IPv4 and IPv6 if specified
        rm -rf ~/.acme.sh/"${ipv4}" 2> /dev/null
        [[ -n "$ipv6" ]] && rm -rf ~/.acme.sh/"${ipv6}" 2> /dev/null
        rm -rf ${certDir} 2> /dev/null
        return 1
    fi

    echo -e "${green}Certificate issued successfully, installing...${plain}"

    # Install certificate
    # Note: acme.sh may report "Reload error" and exit non-zero if reloadcmd fails,
    # but the cert files are still installed. We check for files instead of exit code.
    ~/.acme.sh/acme.sh --installcert --force -d "${ipv4}" \
        --key-file "${certDir}/privkey.pem" \
        --fullchain-file "${certDir}/fullchain.pem" \
        --reloadcmd "${reloadCmd}" 2>&1 || true

    # Verify certificate files exist (don't rely on exit code - reloadcmd failure causes non-zero)
    if [[ ! -f "${certDir}/fullchain.pem" || ! -f "${certDir}/privkey.pem" ]]; then
        echo -e "${red}Certificate files not found after installation${plain}"
        # Cleanup acme.sh data for both IPv4 and IPv6 if specified
        rm -rf ~/.acme.sh/"${ipv4}" 2> /dev/null
        [[ -n "$ipv6" ]] && rm -rf ~/.acme.sh/"${ipv6}" 2> /dev/null
        rm -rf ${certDir} 2> /dev/null
        return 1
    fi

    echo -e "${green}Certificate files installed successfully${plain}"

    # Enable auto-upgrade for acme.sh (ensures cron job runs)
    ~/.acme.sh/acme.sh --upgrade --auto-upgrade > /dev/null 2>&1

    chmod 600 ${certDir}/privkey.pem 2> /dev/null
    chmod 644 ${certDir}/fullchain.pem 2> /dev/null

    # Configure panel to use the certificate
    echo -e "${green}Setting certificate paths for the panel...${plain}"
    "${xui_folder}"/x-ui cert -webCert "${certDir}/fullchain.pem" -webCertKey "${certDir}/privkey.pem"
    if [ $? -ne 0 ]; then
        echo -e "${yellow}Warning: Could not set certificate paths automatically.${plain}"
        echo -e "${yellow}You may need to set them manually in the panel settings.${plain}"
        echo -e "${yellow}Cert path: ${certDir}/fullchain.pem${plain}"
        echo -e "${yellow}Key path: ${certDir}/privkey.pem${plain}"
    else
        echo -e "${green}Certificate paths set successfully!${plain}"
    fi

    echo -e "${green}IP certificate installed and configured successfully!${plain}"
    echo -e "${green}Certificate valid for ~6 days, auto-renews via acme.sh cron job.${plain}"
    echo -e "${yellow}Panel will automatically restart after each renewal.${plain}"
    return 0
}

# Comprehensive manual SSL certificate issuance via acme.sh
ssl_cert_issue() {
    local existing_webBasePath=$("${xui_folder}"/x-ui setting -show true | grep 'webBasePath:' | awk -F': ' '{print $2}' | tr -d '[:space:]' | sed 's#^/##')
    local existing_port=$("${xui_folder}"/x-ui setting -show true | grep 'port:' | awk -F': ' '{print $2}' | tr -d '[:space:]')

    # check for acme.sh first
    if ! command -v ~/.acme.sh/acme.sh &> /dev/null; then
        echo "acme.sh could not be found. Installing now..."
        cd ~ || return 1
        curl -s https://get.acme.sh | sh
        if [ $? -ne 0 ]; then
            echo -e "${red}Failed to install acme.sh${plain}"
            return 1
        else
            echo -e "${green}acme.sh installed successfully${plain}"
        fi
    fi

    # get the domain here, and we need to verify it
    local domain=""
    while true; do
        read -rp "Please enter your domain name: " domain
        domain="${domain// /}" # Trim whitespace

        if [[ -z "$domain" ]]; then
            echo -e "${red}Domain name cannot be empty. Please try again.${plain}"
            continue
        fi

        if ! is_domain "$domain"; then
            echo -e "${red}Invalid domain format: ${domain}. Please enter a valid domain name.${plain}"
            continue
        fi

        break
    done
    echo -e "${green}Your domain is: ${domain}, checking it...${plain}"
    SSL_ISSUED_DOMAIN="${domain}"

    # detect existing certificate and reuse it if present
    local cert_exists=0
    if ~/.acme.sh/acme.sh --list 2> /dev/null | awk '{print $1}' | grep -Fxq "${domain}"; then
        cert_exists=1
        local certInfo=$(~/.acme.sh/acme.sh --list 2> /dev/null | grep -F "${domain}")
        echo -e "${yellow}Existing certificate found for ${domain}, will reuse it.${plain}"
        [[ -n "${certInfo}" ]] && echo "$certInfo"
    else
        echo -e "${green}Your domain is ready for issuing certificates now...${plain}"
    fi

    # create a directory for the certificate
    certPath="/root/cert/${domain}"
    if [ ! -d "$certPath" ]; then
        mkdir -p "$certPath"
    else
        rm -rf "$certPath"
        mkdir -p "$certPath"
    fi

    # get the port number for the standalone server
    local WebPort=80
    read -rp "Please choose which port to use (default is 80): " WebPort
    if [[ -z ${WebPort} ]]; then
        WebPort=80
    elif [[ ! ${WebPort} =~ ^[1-9][0-9]*$ || ${WebPort} -gt 65535 ]]; then
        echo -e "${yellow}Your input ${WebPort} is invalid, will use default port 80.${plain}"
        WebPort=80
    fi
    echo -e "${green}Will use port: ${WebPort} to issue certificates. Please make sure this port is open.${plain}"

    # Stop panel temporarily
    echo -e "${yellow}Stopping panel temporarily...${plain}"
    systemctl stop x-ui 2> /dev/null || rc-service x-ui stop 2> /dev/null

    if [[ ${cert_exists} -eq 0 ]]; then
        # issue the certificate
        ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt --force
        local listen_flag
        listen_flag=$(acme_listen_flag)
        ~/.acme.sh/acme.sh --issue -d "${domain}" ${listen_flag:+"$listen_flag"} --standalone --httpport "${WebPort}" --force
        if [ $? -ne 0 ]; then
            echo -e "${red}Issuing certificate failed, please check logs.${plain}"
            rm -rf ~/.acme.sh/"${domain}"
            systemctl start x-ui 2> /dev/null || rc-service x-ui start 2> /dev/null
            return 1
        else
            echo -e "${green}Issuing certificate succeeded, installing certificates...${plain}"
        fi
    else
        echo -e "${green}Using existing certificate, installing certificates...${plain}"
    fi

    # Setup reload command
    reloadCmd="systemctl restart x-ui || rc-service x-ui restart"
    echo -e "${green}Default --reloadcmd for ACME is: ${yellow}systemctl restart x-ui || rc-service x-ui restart${plain}"
    echo -e "${green}This command will run on every certificate issue and renew.${plain}"
    read -rp "Would you like to modify --reloadcmd for ACME? (y/n): " setReloadcmd
    if [[ "$setReloadcmd" == "y" || "$setReloadcmd" == "Y" ]]; then
        echo -e "\n${green}\t1.${plain} Preset: systemctl reload nginx ; systemctl restart x-ui"
        echo -e "${green}\t2.${plain} Input your own command"
        echo -e "${green}\t0.${plain} Keep default reloadcmd"
        read -rp "Choose an option: " choice
        case "$choice" in
            1)
                echo -e "${green}Reloadcmd is: systemctl reload nginx ; systemctl restart x-ui${plain}"
                reloadCmd="systemctl reload nginx ; systemctl restart x-ui"
                ;;
            2)
                echo -e "${yellow}It's recommended to put x-ui restart at the end${plain}"
                read -rp "Please enter your custom reloadcmd: " reloadCmd
                echo -e "${green}Reloadcmd is: ${reloadCmd}${plain}"
                ;;
            *)
                echo -e "${green}Keeping default reloadcmd${plain}"
                ;;
        esac
    fi

    # install the certificate
    local installOutput=""
    installOutput=$(~/.acme.sh/acme.sh --installcert --force -d "${domain}" \
        --key-file /root/cert/"${domain}"/privkey.pem \
        --fullchain-file /root/cert/"${domain}"/fullchain.pem --reloadcmd "${reloadCmd}" 2>&1)
    local installRc=$?
    echo "${installOutput}"

    local installWroteFiles=0
    if echo "${installOutput}" | grep -q "Installing key to:" && echo "${installOutput}" | grep -q "Installing full chain to:"; then
        installWroteFiles=1
    fi

    if [[ -f "/root/cert/${domain}/privkey.pem" && -f "/root/cert/${domain}/fullchain.pem" && (${installRc} -eq 0 || ${installWroteFiles} -eq 1) ]]; then
        echo -e "${green}Installing certificate succeeded, enabling auto renew...${plain}"
    else
        echo -e "${red}Installing certificate failed, exiting.${plain}"
        if [[ ${cert_exists} -eq 0 ]]; then
            rm -rf ~/.acme.sh/"${domain}"
        fi
        systemctl start x-ui 2> /dev/null || rc-service x-ui start 2> /dev/null
        return 1
    fi

    # enable auto-renew
    ~/.acme.sh/acme.sh --upgrade --auto-upgrade
    if [ $? -ne 0 ]; then
        echo -e "${yellow}Auto renew setup had issues, certificate details:${plain}"
        ls -lah /root/cert/"${domain}"/
        chmod 600 "$certPath"/privkey.pem
        chmod 644 "$certPath"/fullchain.pem
    else
        echo -e "${green}Auto renew succeeded, certificate details:${plain}"
        ls -lah /root/cert/"${domain}"/
        chmod 600 "$certPath"/privkey.pem
        chmod 644 "$certPath"/fullchain.pem
    fi

    # Restart panel
    systemctl start x-ui 2> /dev/null || rc-service x-ui start 2> /dev/null

    # Prompt user to set panel paths after successful certificate installation
    read -rp "Would you like to set this certificate for the panel? (y/n): " setPanel
    if [[ "$setPanel" == "y" || "$setPanel" == "Y" ]]; then
        local webCertFile="/root/cert/${domain}/fullchain.pem"
        local webKeyFile="/root/cert/${domain}/privkey.pem"

        if [[ -f "$webCertFile" && -f "$webKeyFile" ]]; then
            "${xui_folder}"/x-ui cert -webCert "$webCertFile" -webCertKey "$webKeyFile"
            echo -e "${green}Certificate paths set for the panel${plain}"
            echo -e "${green}Certificate File: $webCertFile${plain}"
            echo -e "${green}Private Key File: $webKeyFile${plain}"
            echo ""
            echo -e "${green}Access URL: https://${domain}:${existing_port}/${existing_webBasePath}${plain}"
            echo -e "${yellow}Panel will restart to apply SSL certificate...${plain}"
            systemctl restart x-ui 2> /dev/null || rc-service x-ui restart 2> /dev/null
        else
            echo -e "${red}Error: Certificate or private key file not found for domain: $domain.${plain}"
        fi
    else
        echo -e "${yellow}Skipping panel path setting.${plain}"
    fi

    return 0
}
# Unified interactive SSL setup (domain or IP)
# Sets global `SSL_HOST` to the chosen domain/IP
prompt_and_setup_ssl() {
    local panel_port="$1"
    local web_base_path="$2" # expected without leading slash
    local server_ip="$3"

    local ssl_choice=""

    echo -e "${yellow}Choose SSL certificate setup method:${plain}"
    echo -e "${green}1.${plain} Let's Encrypt for Domain (90-day validity, auto-renews)"
    echo -e "${green}2.${plain} Let's Encrypt for IP Address (6-day validity, auto-renews)"
    echo -e "${green}3.${plain} Custom SSL Certificate (Path to existing files)"
    echo -e "${green}4.${plain} Skip SSL (advanced — behind reverse proxy / SSH tunnel only)"
    echo -e "${blue}Note:${plain} Options 1 & 2 require port 80 open. Option 3 requires manual paths."
    echo -e "${blue}Note:${plain} Option 4 serves the panel over plain HTTP — only safe behind nginx/Caddy or an SSH tunnel."
    read -rp "Choose an option (default 2 for IP): " ssl_choice
    ssl_choice="${ssl_choice// /}" # Trim whitespace

    # Default to 2 (IP cert) if input is empty or invalid (not 1, 3 or 4)
    if [[ "$ssl_choice" != "1" && "$ssl_choice" != "3" && "$ssl_choice" != "4" ]]; then
        ssl_choice="2"
    fi

    case "$ssl_choice" in
        1)
            # User chose Let's Encrypt domain option
            echo -e "${green}Using Let's Encrypt for domain certificate...${plain}"
            if ssl_cert_issue; then
                local cert_domain="${SSL_ISSUED_DOMAIN}"
                if [[ -z "${cert_domain}" ]]; then
                    cert_domain=$(~/.acme.sh/acme.sh --list 2> /dev/null | tail -1 | awk '{print $1}')
                fi

                if [[ -n "${cert_domain}" ]]; then
                    SSL_HOST="${cert_domain}"
                    echo -e "${green}✓ SSL certificate configured successfully with domain: ${cert_domain}${plain}"
                else
                    echo -e "${yellow}SSL setup may have completed, but domain extraction failed${plain}"
                    SSL_HOST="${server_ip}"
                fi
            else
                echo -e "${red}SSL certificate setup failed for domain mode.${plain}"
                SSL_HOST="${server_ip}"
            fi
            ;;
        2)
            # User chose Let's Encrypt IP certificate option
            echo -e "${green}Using Let's Encrypt for IP certificate (shortlived profile)...${plain}"

            # Confirm the auto-detected IP before issuing for it: with asymmetric
            # routing / multi-WAN the echo services can return a transit address.
            local ip_confirm=""
            read -rp "Is ${server_ip} the correct incoming public IPv4 address for this server? [Default y]: " ip_confirm
            if [[ -n "$ip_confirm" && "$ip_confirm" != "y" && "$ip_confirm" != "Y" ]]; then
                server_ip=""
                while [[ -z "$server_ip" ]]; do
                    read -rp "Please enter your server's public IPv4 address: " server_ip
                    server_ip="${server_ip// /}"
                    if [[ ! "$server_ip" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
                        echo -e "${red}Invalid IPv4 address. Please try again.${plain}"
                        server_ip=""
                    fi
                done
            fi

            # Ask for optional IPv6
            local ipv6_addr=""
            read -rp "Do you have an IPv6 address to include? (leave empty to skip): " ipv6_addr
            ipv6_addr="${ipv6_addr// /}" # Trim whitespace

            # Stop panel if running (port 80 needed)
            if [[ $release == "alpine" ]]; then
                rc-service x-ui stop > /dev/null 2>&1
            else
                systemctl stop x-ui > /dev/null 2>&1
            fi

            setup_ip_certificate "${server_ip}" "${ipv6_addr}"
            if [ $? -eq 0 ]; then
                SSL_HOST="${server_ip}"
                echo -e "${green}✓ Let's Encrypt IP certificate configured successfully${plain}"
            else
                echo -e "${red}✗ IP certificate setup failed. Please check port 80 is open.${plain}"
                SSL_HOST="${server_ip}"
            fi

            # Restart panel after SSL is configured (restart applies new cert settings)
            if [[ $release == "alpine" ]]; then
                rc-service x-ui restart > /dev/null 2>&1
            else
                systemctl restart x-ui > /dev/null 2>&1
            fi

            ;;
        3)
            # User chose Custom Paths (User Provided) option
            echo -e "${green}Using custom existing certificate...${plain}"
            local custom_cert=""
            local custom_key=""
            local custom_domain=""

            # 3.1 Request Domain to compose Panel URL later
            read -rp "Please enter domain name certificate issued for: " custom_domain
            custom_domain="${custom_domain// /}" # Remove spaces

            # 3.2 Loop for Certificate Path
            while true; do
                read -rp "Input certificate path (keywords: .crt / fullchain): " custom_cert
                # Strip quotes if present
                custom_cert=$(echo "$custom_cert" | tr -d '"' | tr -d "'")

                if [[ -f "$custom_cert" && -r "$custom_cert" && -s "$custom_cert" ]]; then
                    break
                elif [[ ! -f "$custom_cert" ]]; then
                    echo -e "${red}Error: File does not exist! Try again.${plain}"
                elif [[ ! -r "$custom_cert" ]]; then
                    echo -e "${red}Error: File exists but is not readable (check permissions)!${plain}"
                else
                    echo -e "${red}Error: File is empty!${plain}"
                fi
            done

            # 3.3 Loop for Private Key Path
            while true; do
                read -rp "Input private key path (keywords: .key / privatekey): " custom_key
                # Strip quotes if present
                custom_key=$(echo "$custom_key" | tr -d '"' | tr -d "'")

                if [[ -f "$custom_key" && -r "$custom_key" && -s "$custom_key" ]]; then
                    break
                elif [[ ! -f "$custom_key" ]]; then
                    echo -e "${red}Error: File does not exist! Try again.${plain}"
                elif [[ ! -r "$custom_key" ]]; then
                    echo -e "${red}Error: File exists but is not readable (check permissions)!${plain}"
                else
                    echo -e "${red}Error: File is empty!${plain}"
                fi
            done

            # 3.4 Apply Settings via x-ui binary
            "${xui_folder}"/x-ui cert -webCert "$custom_cert" -webCertKey "$custom_key" > /dev/null 2>&1

            # Set SSL_HOST for composing Panel URL
            if [[ -n "$custom_domain" ]]; then
                SSL_HOST="$custom_domain"
            else
                SSL_HOST="${server_ip}"
            fi

            echo -e "${green}✓ Custom certificate paths applied.${plain}"
            echo -e "${yellow}Note: You are responsible for renewing these files externally.${plain}"

            systemctl restart x-ui > /dev/null 2>&1 || rc-service x-ui restart > /dev/null 2>&1
            ;;
        4)
            echo ""
            echo -e "${red}⚠ Panel will be installed WITHOUT SSL/TLS.${plain}"
            echo -e "${yellow}Login credentials and cookies will travel as plain HTTP.${plain}"
            echo -e "${yellow}Only safe when:${plain}"
            echo -e "${yellow}  • A reverse proxy (nginx, Caddy, Traefik) terminates TLS for you, or${plain}"
            echo -e "${yellow}  • You access the panel exclusively via SSH tunnel${plain}"
            echo ""

            SSL_SCHEME="http"
            SSL_HOST="${server_ip}"

            local bind_local=""
            read -rp "Bind the panel to 127.0.0.1 only? (recommended — forces SSH tunnel / reverse-proxy access) [y/N]: " bind_local
            if [[ "$bind_local" == "y" || "$bind_local" == "Y" ]]; then
                "${xui_folder}"/x-ui setting -listenIP "127.0.0.1" > /dev/null 2>&1
                SSL_HOST="127.0.0.1"
                echo -e "${green}✓ Panel bound to 127.0.0.1 only. It is now unreachable from the public internet.${plain}"
                echo ""
                echo -e "${green}SSH Port Forwarding — open the panel from your local machine via:${plain}"
                echo -e "  Standard SSH command:"
                echo -e "  ${yellow}ssh -L 2222:127.0.0.1:${panel_port} root@${server_ip}${plain}"
                echo -e "  If using an SSH key:"
                echo -e "  ${yellow}ssh -i <sshkeypath> -L 2222:127.0.0.1:${panel_port} root@${server_ip}${plain}"
                echo -e "  Then open in your browser:"
                echo -e "  ${yellow}http://localhost:2222/${web_base_path}${plain}"
                echo ""
                echo -e "${yellow}Alternative: point a reverse proxy (nginx/Caddy) at 127.0.0.1:${panel_port} and let it terminate TLS.${plain}"
            else
                echo -e "${yellow}Panel will listen on all interfaces over plain HTTP. Make sure something else is terminating TLS in front of it.${plain}"
            fi

            systemctl restart x-ui > /dev/null 2>&1 || rc-service x-ui restart > /dev/null 2>&1
            echo -e "${green}✓ SSL setup skipped.${plain}"
            ;;
        *)
            echo -e "${red}Invalid option. Skipping SSL setup.${plain}"
            SSL_HOST="${server_ip}"
            ;;
    esac
}

config_after_update() {
    local panel_needs_restart=0

    echo -e "${yellow}x-ui settings:${plain}"
    "${xui_folder}"/x-ui setting -show true
    "${xui_folder}"/x-ui migrate || return 1

    # Properly detect empty cert by checking if cert: line exists and has content after it
    local existing_cert=$("${xui_folder}"/x-ui setting -getCert true 2> /dev/null | grep 'cert:' | awk -F': ' '{print $2}' | tr -d '[:space:]')
    local existing_port=$("${xui_folder}"/x-ui setting -show true | grep -Eo 'port: .+' | awk '{print $2}')
    local existing_webBasePath=$("${xui_folder}"/x-ui setting -show true | grep -Eo 'webBasePath: .+' | awk '{print $2}' | sed 's#^/##')

    # Get server IP
    local URL_lists=(
        "https://api4.ipify.org"
        "https://ipv4.icanhazip.com"
        "https://v4.api.ipinfo.io/ip"
        "https://ipv4.myexternalip.com/raw"
        "https://4.ident.me"
        "https://check-host.net/ip"
    )
    local server_ip=""
    for ip_address in "${URL_lists[@]}"; do
        local response=$(curl -s -w "\n%{http_code}" --max-time 3 "${ip_address}" 2> /dev/null)
        local http_code=$(echo "$response" | tail -n1)
        local ip_result=$(echo "$response" | head -n-1 | tr -d '[:space:]"')
        if [[ "${http_code}" == "200" && "${ip_result}" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
            server_ip="${ip_result}"
            break
        fi
    done

    if [[ -z "$server_ip" ]]; then
        echo -e "${yellow}Could not auto-detect server IP from any provider.${plain}"
        while [[ -z "$server_ip" ]]; do
            read -rp "Please enter your server's public IPv4 address: " server_ip
            server_ip="${server_ip// /}"
            if [[ ! "$server_ip" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
                echo -e "${red}Invalid IPv4 address. Please try again.${plain}"
                server_ip=""
            fi
        done
    fi

    # Handle missing/short webBasePath
    if [[ ${#existing_webBasePath} -lt 4 ]]; then
        echo -e "${yellow}WebBasePath is missing or too short. Generating a new one...${plain}"
        local config_webBasePath=$(gen_random_string 18)
        "${xui_folder}"/x-ui setting -webBasePath "${config_webBasePath}"
        existing_webBasePath="${config_webBasePath}"
        panel_needs_restart=1
        echo -e "${green}New WebBasePath: ${config_webBasePath}${plain}"
    fi

    # Check and prompt for SSL if missing. The web updater runs detached
    # without a TTY, so never enter an interactive certificate flow there.
    if [[ -z "$existing_cert" ]]; then
        if [[ "${XUI_NONINTERACTIVE:-0}" == "1" || ! -t 0 ]]; then
            echo -e "${yellow}No SSL certificate detected; skipping interactive SSL setup during automatic update.${plain}"
            echo -e "${yellow}Configure SSL later from panel settings or with 'x-ui'.${plain}"
            return 0
        fi
        echo ""
        echo -e "${red}═══════════════════════════════════════════${plain}"
        echo -e "${red}      ⚠ NO SSL CERTIFICATE DETECTED ⚠     ${plain}"
        echo -e "${red}═══════════════════════════════════════════${plain}"
        echo -e "${yellow}For security, SSL certificate is MANDATORY for all panels.${plain}"
        echo -e "${yellow}Let's Encrypt now supports both domains and IP addresses!${plain}"
        echo ""

        # Prompt and setup SSL (domain or IP)
        prompt_and_setup_ssl "${existing_port}" "${existing_webBasePath}" "${server_ip}"
        if [ $? -eq 0 ]; then
            panel_needs_restart=1
            echo -e "${green}SSL certificate setup completed successfully!${plain}"
            echo ""
            echo -e "${green}═══════════════════════════════════════════${plain}"
            echo -e "${green}     Panel Access Information              ${plain}"
            echo -e "${green}═══════════════════════════════════════════${plain}"
            echo -e "${green}Access URL: https://${SSL_HOST}:${existing_port}/${existing_webBasePath}${plain}"
            echo -e "${green}═══════════════════════════════════════════${plain}"
            echo -e "${yellow}⚠ SSL Certificate: Enabled and configured${plain}"
        else
            echo -e "${red}SSL setup failed. Please configure SSL manually.${plain}"
            echo -e "${yellow}Run 'x-ui' and choose the SSL certificate option.${plain}"
        fi
    else
        echo -e "${green}SSL certificate is already configured${plain}"
        # Show access URL with existing certificate
        local cert_domain=$(basename "$(dirname "$existing_cert")")
        echo ""
        echo -e "${green}═══════════════════════════════════════════${plain}"
        echo -e "${green}     Panel Access Information              ${plain}"
        echo -e "${green}═══════════════════════════════════════════${plain}"
        echo -e "${green}Access URL: https://${cert_domain}:${existing_port}/${existing_webBasePath}${plain}"
        echo -e "${green}═══════════════════════════════════════════${plain}"
    fi

    if [[ "$panel_needs_restart" -eq 1 ]]; then
        echo -e "${yellow}Restarting panel to apply the new web base path...${plain}"
        systemctl restart x-ui 2> /dev/null || rc-service x-ui restart 2> /dev/null
    fi
}

# setup_fail2ban auto-installs and configures fail2ban for the IP Limit feature
# by invoking the freshly downloaded x-ui CLI. IP Limit is load-bearing on
# fail2ban (without it the panel disables the limitIp field and zeroes existing
# limits), so updating an older install should make it work without a manual
# trip through the IP Limit menu. Non-fatal: a fail2ban failure must never abort
# the update. XUI_ENABLE_FAIL2BAN is honored (load_xui_env exports it from the
# persisted env file, so a deliberate opt-out survives updates).
setup_fail2ban() {
    if [[ -n "${XUI_ENABLE_FAIL2BAN+x}" && "${XUI_ENABLE_FAIL2BAN}" != "true" ]]; then
        echo -e "${yellow}XUI_ENABLE_FAIL2BAN=${XUI_ENABLE_FAIL2BAN}, skipping Fail2ban auto-setup.${plain}"
        return 0
    fi

    if [[ ! -x /usr/bin/x-ui ]]; then
        echo -e "${yellow}x-ui CLI not found; skipping Fail2ban auto-setup.${plain}"
        return 0
    fi

    # Scripts older than v3.4.0 have no setup-fail2ban and exit 0 from the
    # usage banner, which would read as success here.
    if ! grep -q '"setup-fail2ban")' /usr/bin/x-ui; then
        echo -e "${yellow}This x-ui.sh predates 'x-ui setup-fail2ban'; skipping Fail2ban auto-setup.${plain}"
        return 0
    fi

    echo -e "${green}Setting up Fail2ban for the IP Limit feature...${plain}"
    if /usr/bin/x-ui setup-fail2ban; then
        echo -e "${green}Fail2ban setup complete.${plain}"
    else
        echo -e "${yellow}Fail2ban setup did not finish; IP Limit stays disabled until you run 'x-ui' and open the IP Limit menu. Continuing.${plain}"
    fi
    return 0
}

# Lands a systemd unit file at ${xui_service}/x-ui.service via a temp file +
# atomic mv, so a failed cp/curl or an interrupted mv never leaves a
# truncated unit file at the live path -- systemd would then fail to parse
# it on the next daemon-reload/start. Same pattern already used for
# /usr/bin/x-ui elsewhere in this script. source_is_url picks cp (from a
# file already extracted from the release tarball) vs curl (GitHub fallback).
_install_xui_service_unit() {
    local source="$1"
    local source_is_url="$2"
    local dest="${xui_service}/x-ui.service"
    local temp_file="${dest}.tmp.$$"

    rm -f "$temp_file"
    if [[ "$source_is_url" == "true" ]]; then
        ${curl_bin} -fLRo "$temp_file" "$source" > /dev/null 2>&1
    else
        cp -f "$source" "$temp_file" > /dev/null 2>&1
    fi
    if [[ $? -ne 0 ]]; then
        rm -f "$temp_file"
        return 1
    fi
    if [[ ! -s "$temp_file" ]]; then
        rm -f "$temp_file"
        return 1
    fi
    mv -f "$temp_file" "$dest"
    if [[ $? -ne 0 ]]; then
        rm -f "$temp_file"
        return 1
    fi
    return 0
}

# Older tags predate some of these files (x-ui.rc arrived in v2.8.4). Serving
# main's copy against an old binary is the mismatch this pinning exists to
# prevent, so probe before the old install is removed and refuse the tag.
# Retry a failed transport over IPv4 without mixing partial stdout with the retry.
release_curl() {
    local output
    if output=$("${curl_bin:-curl}" "$@"); then
        printf '%s' "$output"
        return 0
    fi
    "${curl_bin:-curl}" -4 "$@"
}

resolve_latest_tag() {
    local url tag page

    # Prefer GitHub's public /releases/latest redirect. This does not require
    # the REST API and therefore avoids the unauthenticated API rate limit.
    url=$(release_curl -sSLI -o /dev/null -w '%{url_effective}'         --retry 5 --retry-delay 3 --connect-timeout 15 --max-time 60         "https://github.com/SawaMEN/3x-ui/releases/latest" 2>/dev/null)
    tag=${url##*/tag/}
    if [[ "$tag" != "$url" && -n "$tag" && "$tag" != "latest" ]]; then
        printf '%s\n' "$tag"
        return 0
    fi

    # Some proxies/CDNs do not expose the final URL for HEAD requests.
    # Fall back to the public release HTML page, still without using the API.
    page=$(release_curl -fsSL         --retry 5 --retry-delay 3 --connect-timeout 15 --max-time 60         "https://github.com/SawaMEN/3x-ui/releases/latest" 2>/dev/null) || return 1
    tag=$(printf '%s' "$page"         | grep -oE '/SawaMEN/3x-ui/releases/tag/[^"?#]+'         | head -n 1         | sed 's#.*/tag/##')
    [[ -n "$tag" ]] || return 1
    printf '%s\n' "$tag"
}

verify_release_checksum() {
    local url="$1" file="$2" sums="$2.sha256" code expected actual
    rm -f -- "$sums"
    # Missing or unreachable checksums are not evidence that an archive is
    # authentic. Never execute a release payload without a verified digest.
    if ! code=$(release_curl -sL --retry 3 --retry-delay 3 --connect-timeout 15 --max-time 60 -o "$sums" -w '%{http_code}' "$url.sha256"); then
        rm -f -- "$sums"
        echo "Cannot retrieve release SHA-256; installation unchanged." >&2
        return 1
    fi
    if [[ "$code" != 200 || ! -s "$sums" ]]; then
        rm -f -- "$sums"
        echo "Release SHA-256 is unavailable or invalid (HTTP $code); installation unchanged." >&2
        return 1
    fi
    expected=$(awk 'NR == 1 {print $1}' "$sums") || { rm -f -- "$sums"; return 1; }
    actual=$(sha256sum -- "$file" | awk '{print $1}') || { rm -f -- "$sums"; return 1; }
    rm -f -- "$sums"
    if [[ ! "$expected" =~ ^[0-9a-f]{64}$ || "$expected" != "$actual" ]]; then
        echo "Release checksum mismatch or malformed checksum sidecar; installation unchanged." >&2
        return 1
    fi
    echo "Release archive SHA-256 verified: $actual"
}


# The fork's old stable tags predate the core migration. Default commands
# select a compatible build; explicitly requested versions are never substituted.
select_release_tag() {
    local requested="${1:-}" status
    if [[ -z "$requested" ]]; then
        requested=$(resolve_latest_tag) || return 1
        status=$(release_curl -sL --retry 2 --connect-timeout 15 --max-time 60 -o /dev/null -w '%{http_code}' \
            "https://raw.githubusercontent.com/SawaMEN/3x-ui/${requested}/scripts/migration/core-migration.sh")
        if [[ "$status" == 404 ]]; then
            status=$(release_curl -sL --retry 2 --connect-timeout 15 --max-time 60 -o /dev/null -w '%{http_code}' \
                "https://raw.githubusercontent.com/SawaMEN/3x-ui/${requested}/core-migration.sh")
        fi
        case "$status" in
            200) ;;
            404)
                echo "Latest stable ${requested} predates the current core; selecting the project's dev build (dev-latest)." >&2
                requested=dev-latest ;;
            *) echo "Cannot check compatibility of ${requested} (HTTP ${status}); installation unchanged." >&2; return 1 ;;
        esac
    fi
    [[ "$requested" != dev ]] || requested=dev-latest
    printf '%s\n' "$requested"
}

rewrite_release_service_paths() {
    local file="$1" kind="$2" line temp escaped exec_path working_path
    [[ "$xui_folder" != /usr/local/x-ui ]] || return 0
    escaped="${xui_folder//\\/\\\\}"
    escaped="${escaped//\"/\\\"}"
    if [[ "$kind" == systemd ]]; then
        escaped="${escaped//%/%%}"
        working_path="${xui_folder//%/%%}"
        exec_path="${escaped//\$/\$\$}"
    else
        escaped="${escaped//\$/\\\$}"
        escaped="${escaped//\`/\\\`}"
    fi
    temp=$(mktemp "${file}.paths.XXXXXX") || return 1
    while IFS= read -r line || [[ -n "$line" ]]; do
        case "$kind:$line" in
            systemd:WorkingDirectory=*) printf 'WorkingDirectory=%s/\n' "$working_path" ;;
            systemd:ExecStart=*) printf 'ExecStart=/usr/bin/env -- "%s/x-ui"\n' "$exec_path" ;;
            openrc:command=*) printf 'command="%s/x-ui"\n' "$escaped" ;;
            'openrc:    cd /usr/local/x-ui || return 1') printf '    cd "%s" || return 1\n' "$escaped" ;;
            *) printf '%s\n' "$line" ;;
        esac
    done < "$file" > "$temp" || { rm -f "$temp"; return 1; }
    mv -f "$temp" "$file"
}

prepare_release_host_files() {
    local ref="$1" file unit
    for file in x-ui.sh x-ui-core.sh; do
        [[ -s "$cm_stage/x-ui/$file" ]] && bash -n "$cm_stage/x-ui/$file" || {
            echo "Release management script is missing or invalid: $file. Installation unchanged." >&2
            return 1
        }
    done
    if [[ "$release" == alpine ]]; then
        file="$cm_stage/x-ui/x-ui.rc"
        if [[ ! -s "$file" ]]; then
            download_release_asset "https://raw.githubusercontent.com/SawaMEN/3x-ui/$ref/deploy/openrc/x-ui.rc" "$file" ||
                download_release_asset "https://raw.githubusercontent.com/SawaMEN/3x-ui/$ref/x-ui.rc" "$file" || return 1
        fi
        [[ -s "$file" ]] && sh -n "$file" || return 1
        rewrite_release_service_paths "$file" openrc || return 1
        return 0
    fi
    case "$release" in
        ubuntu|debian|armbian) unit=x-ui.service.debian ;;
        arch|manjaro|parch) unit=x-ui.service.arch ;;
        *) unit=x-ui.service.rhel ;;
    esac
    if [[ -s "$cm_stage/x-ui/x-ui.service" ]]; then unit=x-ui.service; fi
    cm_service_unit="$cm_stage/x-ui/$unit"
    if [[ ! -s "$cm_service_unit" ]]; then
        download_release_asset "https://raw.githubusercontent.com/SawaMEN/3x-ui/$ref/deploy/systemd/$unit" "$cm_service_unit" ||
            download_release_asset "https://raw.githubusercontent.com/SawaMEN/3x-ui/$ref/$unit" "$cm_service_unit" || return 1
    fi
    [[ -s "$cm_service_unit" ]] && grep -q '^\[Service\]$' "$cm_service_unit" && grep -q '^ExecStart=' "$cm_service_unit" && grep -q '^WorkingDirectory=' "$cm_service_unit" || {
        echo "Release systemd unit is missing or invalid; installation unchanged." >&2
        return 1
    }
    rewrite_release_service_paths "$cm_service_unit" systemd
}

# Downloads a release asset with bounded retries. Some hosts have broken or
# partially configured IPv6 routes; in that case curl may fail before it ever
# reaches GitHub even though IPv4 works. Retry normally first, then fall back
# to IPv4 without hiding curl's useful error output from console/web logs.
download_release_asset() {
    local url="$1"
    local dest="$2"
    local attempt curl_rc=1 offset
    local -a options=(-fL --retry 0 --connect-timeout 15 --max-time 420
        --speed-limit 8192 --speed-time 60)
    local -a ip_options resume_options

    # Reconnect at most every 7 minutes while downloading, resuming from
    # the existing byte offset instead of restarting the whole update.
    # Never interrupt the later offline installation/migration phases.
    rm -f -- "$dest"
    download_http_status=""
    for ((attempt = 1; attempt <= 5; attempt++)); do
        ip_options=()
        resume_options=()
        if (( attempt > 1 )); then
            ip_options=(-4)
        fi
        offset=0
        if [[ -f "$dest" ]]; then
            offset=$(wc -c < "$dest") || return 1
        fi
        if declare -F report_update_progress >/dev/null && [[ "$url" == *x-ui-linux-*.tar.gz ]]; then
            report_update_progress "Скачивание архива — попытка $attempt/5"
        fi
        if (( offset > 0 )); then
            echo "Resuming release download at byte $offset (attempt $attempt/5)..."
            resume_options=(-C -)
        else
            echo "Downloading release (attempt $attempt/5)..."
        fi

        if download_http_status=$("${curl_bin:-curl}" "${ip_options[@]}" "${options[@]}" "${resume_options[@]}" -w '%{http_code}' -o "$dest" "$url"); then
            return 0
        else
            curl_rc=$?
        fi

        # A CDN that does not support byte ranges cannot safely append.
        # Retry from zero only in this explicit case; otherwise keep partial
        # data for the next attempt and verify the complete SHA-256 afterward.
        if (( curl_rc == 33 )) && (( offset > 0 )); then
            echo "GitHub mirror rejected resume; restarting this download..." >&2
            rm -f -- "$dest"
        fi
        case "$download_http_status" in
            400|401|403|404|410|422)
                return "$curl_rc" ;;
        esac
        if (( attempt < 5 )); then
            echo "Download interrupted (HTTP ${download_http_status:-unknown}, curl $curl_rc); retrying over IPv4..." >&2
            sleep 2
        fi
    done
    return "$curl_rc"
}

# Called only while both updater locks are held, before creating this run's files.
# Restrict deletion to known updater artifacts and explicitly verified snapshots.
cleanup_update_artifacts() {
    local parent="$1" root="$2" old marker size removed=0 reclaimed=0 before after
    [[ "$parent" == /* && "$parent" != / && -d "$parent" && ! -L "$parent" ]] || return 1
    [[ "$root" == "$parent/x-ui" && ! -L "$root" ]] || return 1
    before=$(df -Pk -- "$parent" | awk 'END {print $4}') || return 1
    echo "Checking old and incomplete update files before download..."
    while IFS= read -r -d '' old; do
        [[ ! -L "$old" && ( -f "$old" || -d "$old" ) ]] || continue
        [[ "$old" != "${xui_download_archive:-}" && "$old" != "${cm_stage:-}" ]] || continue
        if [[ "$old" == "$parent"/x-ui-upgrade.* ]]; then
            marker="$old/.x-ui-upgrade-verified"
            [[ -f "$marker" && ! -L "$marker" ]] || continue
            [[ "$(cat -- "$marker")" == 'x-ui verified upgrade v1' ]] || continue
        fi
        size=$(du -sk -- "$old" 2>/dev/null | awk '{print $1}') || size=0
        [[ "$size" =~ ^[0-9]+$ ]] || size=0
        if rm -rf -- "$old"; then
            removed=$((removed + 1))
            reclaimed=$((reclaimed + size))
            echo "Removed update artifact: $old (${size} KiB)"
        else
            echo "Cannot remove update artifact: $old" >&2
        fi
    done < <(
        find "$parent" -mindepth 1 -maxdepth 1 \( \
            -type f \( -name '.x-ui-download.??????.tar.gz' -o -name '.x-ui-download.??????.tar.gz.sha256' \
                -o -name '.x-ui-download.??????.tar.gz.part' -o -name '.x-ui-download.??????.tar.gz.sha256.part' \
                -o -name '.core-migration.??????' -o -name 'x-ui-linux-amd64.tar.gz' -o -name 'x-ui-linux-arm64.tar.gz' \
                -o -name 'x-ui-linux-amd64.tar.gz.part' -o -name 'x-ui-linux-arm64.tar.gz.part' -o -name 'x-ui-linux-amd64.tar.gz.sha256' -o -name 'x-ui-linux-arm64.tar.gz.sha256' \) \
            -o -type d \( -name '.x-ui-release.??????' -o -name 'x-ui-upgrade.*' \) \) -print0 2>/dev/null
        if [[ -d "$root" && ! -L "$root" ]]; then
            find "$root" -mindepth 1 -maxdepth 1 -type d -name '.core-stage.????????' -print0 2>/dev/null
        fi
    )
    after=$(df -Pk -- "$parent" | awk 'END {print $4}') || return 1
    echo "Update cleanup: removed ${removed} artifacts, reclaimed ${reclaimed} KiB; free space ${before} -> ${after} KiB."
}

# Hold the download lock for the entire run. Briefly hold the migration lock
# during cleanup; the release's migration helper acquires that lock later.
acquire_update_download_lock() {
    local parent="$1" install_lock_fd status=0
    command -v flock >/dev/null 2>&1 || return 1
    exec {xui_download_lock_fd}>"$parent/.x-ui-download.lock" || return 1
    if ! flock -n "$xui_download_lock_fd"; then
        exec {xui_download_lock_fd}>&-
        unset xui_download_lock_fd
        return 1
    fi
    if ! exec {install_lock_fd}>"$parent/.x-ui-upgrade.lock"; then
        exec {xui_download_lock_fd}>&-
        unset xui_download_lock_fd
        return 1
    fi
    if ! flock -n "$install_lock_fd"; then
        exec {install_lock_fd}>&-
        exec {xui_download_lock_fd}>&-
        unset xui_download_lock_fd
        return 1
    fi
    cleanup_update_artifacts "$parent" "${xui_folder:-$parent/x-ui}" || status=1
    flock -u "$install_lock_fd" || status=1
    exec {install_lock_fd}>&-
    if (( status != 0 )); then
        exec {xui_download_lock_fd}>&-
        unset xui_download_lock_fd
    fi
    return "$status"
}

# Cheap pre-download guard. The exact unpacked size is verified later by
# core_migration_check_space; this prevents an obviously full disk from
# accepting another large archive before that check can run.
preflight_update_download_space() {
    local parent="$1" installed_kib free_kib required_kib
    installed_kib=$(du -sk -- "$xui_folder" 2>/dev/null | awk '{print $1}') || return 1
    free_kib=$(df -Pk -- "$parent" | awk 'END {print $4}') || return 1
    [[ "$installed_kib" =~ ^[0-9]+$ && "$free_kib" =~ ^[0-9]+$ ]] || return 1
    # Budget an archive and one new working copy, plus 256 MiB for safety.
    # This intentionally remains only a preliminary estimate; the exact
    # disk-space guard after downloading must not be removed.
    required_kib=$((2 * installed_kib + 262144))
    (( required_kib >= 524288 )) || required_kib=524288
    if (( free_kib < required_kib )); then
        xui_update_error="Insufficient space before downloading update: need at least ${required_kib} KiB free, have ${free_kib} KiB on $parent. Nothing downloaded."
        echo "$xui_update_error" >&2
        return 1
    fi
}

report_update_progress() {
    [[ "${xui_update_run_id:-0}" != 0 ]] || return 0
    _write_update_status "pending" "0" "$1"
}

update_x-ui() {
    load_xui_env || _fail "Cannot load x-ui service environment; current installation was not changed"
    xui_folder="${XUI_MAIN_FOLDER:-/usr/local/x-ui}"
    xui_service="${XUI_SERVICE:-/etc/systemd/system}"
    if [[ -z "${XUI_UPDATE_STATUS_FILE:-}" ]]; then
        xui_update_status_file="${XUI_DB_FOLDER:-/etc/x-ui}/update-status.json"
        [[ "$xui_update_status_file" == /* ]] || xui_update_status_file="$xui_folder/$xui_update_status_file"
    fi
    local install_parent="${xui_folder%/x-ui}"
    if [[ "$xui_folder" != /*/x-ui || "${install_parent}" == "${xui_folder}" || -z "${install_parent}" ]]; then
        _fail "ERROR: XUI_MAIN_FOLDER must end with /x-ui (current: ${xui_folder})."
    fi
    if ! cd "${install_parent}"; then
        _fail "ERROR: Cannot enter x-ui installation parent directory: ${install_parent}"
    fi

    if [ -f "${xui_folder}/x-ui" ]; then
        current_xui_version=$("${xui_folder}"/x-ui --panel-version 2>/dev/null) ||
            current_xui_version=$("${xui_folder}"/x-ui -v)
        echo -e "${green}Current x-ui version: ${current_xui_version}${plain}"
    else
        _fail "ERROR: Current x-ui version: unknown"
    fi

    # Prevent multiple launches from filling a small VPS with parallel assets.
    # Older stage/download remnants are cleaned only after acquiring the lock.
    acquire_update_download_lock "$install_parent" || _fail "Another panel update is in progress or the update lock is unavailable. Existing installation unchanged."
    echo -e "${green}Downloading new x-ui version...${plain}"
    report_update_progress "Выбор версии обновления"

    # XUI_UPDATE_TAG lets the panel target a specific release tag (e.g. the
    # rolling dev-latest pre-release). Empty keeps the default latest-stable flow.
    tag_version=$(select_release_tag "${XUI_UPDATE_TAG:-}") || _fail "ERROR: Cannot select a compatible panel release. Current installation was not changed."
    echo -e "Got x-ui latest version: ${tag_version}, beginning the installation..."

    # Keep scripts and service files pinned to exactly the same Git ref as the
    # release archive. This is especially important for dev-latest: main may
    # advance after the rolling asset was built, creating a binary/script mismatch.
    script_ref="${tag_version}"

    # The unit files are only fetched when the release tarball lacks them, so
    # they are checked at that point instead of here.


    local machine_arch
    machine_arch="$(arch)"
    preflight_update_download_space "$install_parent" || _fail "Release download cancelled: insufficient disk space or disk usage could not be measured. Existing installation unchanged."
    # A second web/console updater must not overwrite or remove this download.
    local archive
    archive=$(mktemp "${install_parent}/.x-ui-download.XXXXXX.tar.gz") || _fail "Cannot create release download"
    xui_download_archive="$archive"
    local asset_url="https://github.com/SawaMEN/3x-ui/releases/download/${tag_version}/x-ui-linux-${machine_arch}.tar.gz"
    report_update_progress "Скачивание обновления (${tag_version})"

    if ! download_release_asset "${asset_url}" "${archive}"; then
        rm -f "${archive}"
        if [[ "${download_http_status:-}" == 404 ]]; then
            _fail "ERROR: Release ${tag_version} has no x-ui-linux-${machine_arch}.tar.gz asset (HTTP 404). The build may still be publishing or this architecture is unsupported. Current installation was not changed."
        fi
        _fail "ERROR: Failed to download x-ui release ${tag_version} (HTTP ${download_http_status:-unknown}). See curl output above for the network/TLS error. Current installation was not changed."
    fi
    if [[ ! -s "${archive}" ]]; then
        rm -f "${archive}"
        _fail "ERROR: Downloaded x-ui release archive is empty, please be sure that your server can access GitHub"
    fi

    # Validate before unpacking, sourcing executable helpers or stopping x-ui.
    report_update_progress "Проверка архива и SHA-256"
    verify_release_checksum "$asset_url" "$archive" || _fail "Release checksum verification failed; existing installation unchanged."

    # Validate the complete archive before touching the running installation.
    # A corrupt/truncated asset used to be discovered only after the old binary
    # and service unit had already been removed.
    if ! tar -tzf "${archive}" > /dev/null 2>&1; then
        rm -f "${archive}"
        _fail "ERROR: Downloaded x-ui release archive is invalid or truncated. The current installation was not changed."
    fi
    if ! tar -tzf "${archive}" 2> /dev/null | grep -Eq '^(\./)?x-ui/x-ui$'; then
        rm -f "${archive}"
        _fail "ERROR: Release archive does not contain x-ui/x-ui. The current installation was not changed."
    fi

    local cm_helper
    cm_helper=$(mktemp "${install_parent}/.core-migration.XXXXXX") || _fail "Cannot prepare migration helper"
    if ! tar -xOf "${archive}" x-ui/core-migration.sh > "$cm_helper"; then
        rm -f "$cm_helper"
        _fail "Release ${tag_version} predates the new core migration and cannot be installed by this updater. Use x-ui update-dev (or the web DEV channel), or a newer stable release. Current installation was not changed"
    fi
    source "$cm_helper"
    rm -f "$cm_helper"
    # Keep the download lock until EXIT; the migration helper separately
    # acquires .x-ui-upgrade.lock without an unlock/relock race.
    report_update_progress "Подготовка обновления и резервной копии"
    core_migration_prepare_archive "$archive" || _fail "Release preflight failed (see error above); current installation was not changed"
    prepare_release_host_files "${script_ref}" || _fail "Release service/menu preflight failed; current installation was not changed"

    if [[ -e ${xui_folder}/ ]]; then
        # Arm recovery before stopping: a signal between stop and snapshot
        # must still restart the untouched original installation.
        cm_stopped=1
        echo -e "${green}Stopping x-ui...${plain}"
        report_update_progress "Остановка службы x-ui"
        if [[ $release == "alpine" ]]; then
            if [ -f "/etc/init.d/x-ui" ]; then
                rc-service x-ui stop > /dev/null 2>&1 || _fail "Cannot stop x-ui for offline migration"
                core_migration_begin || _fail "Cannot snapshot installation; no release files replaced"
                if [[ "${cm_was_enabled:-0}" == 1 ]]; then rc-update del x-ui > /dev/null 2>&1 || _fail "Cannot disable old x-ui service before replacement"; fi
                echo -e "${green}Removing old service unit version...${plain}"
                rm -f /etc/init.d/x-ui > /dev/null 2>&1
            else
                rm -f "${archive}"
                _fail "ERROR: x-ui service unit not installed."
            fi
        else
            if [ -f "${xui_service}/x-ui.service" ]; then
                # A stale unit file may exist without having been loaded by
                # systemd. Reload it, then stop only an actually running panel.
                systemctl daemon-reload > /dev/null 2>&1 || _fail "Cannot reload x-ui systemd unit"
                if systemctl is-active --quiet x-ui.service; then
                    systemctl stop x-ui.service > /dev/null 2>&1 || _fail "Cannot stop x-ui for offline migration"
                fi
                core_migration_begin || _fail "Cannot snapshot installation; no release files replaced"
                if [[ "${cm_was_enabled:-0}" == 1 ]]; then systemctl disable x-ui > /dev/null 2>&1 || _fail "Cannot disable old x-ui service before replacement"; fi
                echo -e "${green}Removing old systemd unit version...${plain}"
                rm "${xui_service}/x-ui.service" -f > /dev/null 2>&1
                systemctl daemon-reload > /dev/null 2>&1 || _fail "Cannot reload service definitions before replacement"
            else
                rm -f "${archive}"
                _fail "ERROR: x-ui systemd unit not installed."
            fi
        fi
        # Kill any leftover mtg (MTProto) sidecars. x-ui runs them outside its own
        # lifecycle, so on Linux a stale one can survive the stop and keep holding
        # an inbound port with an outdated secret, silently breaking new clients.
        # The new panel replaces legacy mtg sidecars with Telemt on start.
        pkill -f 'mtg-linux-[^ ]* run ' > /dev/null 2>&1 || true
        pkill -f 'tuic-server.*-c .*bin/tuic/tuic_[0-9]+\.json' > /dev/null 2>&1 || true
        echo -e "${green}Removing old x-ui version...${plain}"
        rm "${xui_folder}" -f > /dev/null 2>&1
        rm "${xui_folder}/x-ui.service" -f > /dev/null 2>&1
        rm "${xui_folder}/x-ui.service.debian" -f > /dev/null 2>&1
        rm "${xui_folder}/x-ui.service.arch" -f > /dev/null 2>&1
        rm "${xui_folder}/x-ui.service.rhel" -f > /dev/null 2>&1
        rm "${xui_folder}/x-ui" -f > /dev/null 2>&1
        rm "${xui_folder}/x-ui.sh" -f > /dev/null 2>&1
        echo -e "${green}Removing old mtg version...${plain}"
        rm "${xui_folder}/bin/mtg-linux-${machine_arch}" -f > /dev/null 2>&1
        echo -e "${green}Removing old README and LICENSE file...${plain}"
        rm "${xui_folder}/bin/README.md" -f > /dev/null 2>&1
        rm "${xui_folder}/bin/LICENSE" -f > /dev/null 2>&1
    else
        rm -f "${archive}"
        _fail "ERROR: x-ui not installed."
    fi

    local telemt_was_installed=0
    local telemt_preserved_binary=""
    if [[ -x "${xui_folder}/bin/telemt" ]]; then
        telemt_was_installed=1
        telemt_preserved_binary="$(mktemp "${TMPDIR:-/tmp}/x-ui-telemt.XXXXXX")" || _fail "Cannot create Telemt backup"
        cp -p "${xui_folder}/bin/telemt" "${telemt_preserved_binary}" || _fail "Cannot preserve installed Telemt"
    fi
    local preserve_legacy_mita=0
    if [[ -x "${xui_folder}/bin/mita" ]] &&
        [[ "$(timeout 5 "${xui_folder}/bin/mita" --xui-speed-broker-version 2>/dev/null)" == xui-speed-broker-v1 ]]; then
        preserve_legacy_mita=1
        cm_core_tar_args+=(--exclude=x-ui/bin/mita)
    fi
    echo -e "${green}Installing new x-ui version...${plain}"
    report_update_progress "Установка файлов панели"
    if ! tar xzf "${archive}" "${cm_core_tar_args[@]}" -C "${install_parent}" > /dev/null 2>&1; then
        rm -f "${archive}"
        _fail "ERROR: Failed to extract the x-ui release archive -- restoring the previous installation from its snapshot"
    fi
    rm -f "${archive}"
    if ! cd "${xui_folder}" || [[ ! -s "${xui_folder}/x-ui" ]]; then
        _fail "ERROR: Extracted x-ui archive is missing the x-ui binary -- restoring the previous installation from its snapshot"
    fi
    if declare -F core_migration_restore_selected_core >/dev/null; then
        core_migration_restore_selected_core || _fail "Failed to retain installed core"
    fi
    chmod +x x-ui > /dev/null 2>&1

    local owner_binary="hiddify-core-linux-${machine_arch}"
    if [[ -f bin/owner-core && "$(cat bin/owner-core)" == vetroff ]]; then
        owner_binary="vetroff-core-linux-${machine_arch}"
    fi
    chmod +x x-ui "bin/$owner_binary" || _fail "Managed core binary missing"
    if [[ "${preserve_legacy_mita}" == 1 ]]; then
        rm -f bin/mieru-release.json
        echo -e "${yellow}Existing speed-enabled Mita preserved for compatibility; fresh installations use official Mita.${plain}"
    fi
    # Sudoku is downloaded explicitly from its component card.
    rm -rf -- bin/optional/sudoku
    # Release archives may contain Telemt, but it must stay opt-in.
    if [[ "${telemt_was_installed}" == 1 ]]; then
        install -m 0755 -o root -g root "${telemt_preserved_binary}" bin/telemt || _fail "Cannot restore installed Telemt"
        rm -f -- "${telemt_preserved_binary}"
    else
        rm -f bin/telemt
        systemctl disable --now telemt-update.timer > /dev/null 2>&1 || true
    fi
    [[ -f telemt-meko-fix.sh ]] && chmod 0755 telemt-meko-fix.sh
    [[ -f telemt-update.sh ]] && chmod 0755 telemt-update.sh
    [[ ! -f hiddify-core-update.sh ]] || chmod 0755 hiddify-core-update.sh
    # Replace managed units on upgrades while preserving the user's settings.
    # Standalone telemt.service remains opt-in; MTProto inbounds run as sidecars.
    if [[ $release != "alpine" ]]; then
        if [[ ! -f bin/owner-core && -f hiddify-core-update.service && -f hiddify-core-update.timer ]]; then
            sed "s|/usr/local/x-ui/hiddify-core-update.sh|${xui_folder}/hiddify-core-update.sh|"                 hiddify-core-update.service > "${xui_service}/hiddify-core-update.service"
            install -m 0644 hiddify-core-update.timer "${xui_service}/hiddify-core-update.timer"
        fi
        for unit in telemt.service telemt-meko-fix.service telemt-update.service telemt-update.timer; do
            [[ ! -f "$unit" ]] || install -m 0644 "$unit" "${xui_service}/$unit"
        done
        systemctl daemon-reload > /dev/null 2>&1 || _fail "Cannot reload component service definitions"
    fi
    [[ -f bin/pingtunnel ]] && chmod 0755 bin/pingtunnel
    [[ -f bin/trusttunnel_endpoint ]] && chmod 0755 bin/trusttunnel_endpoint
    if [[ -f bin/tuic-server ]]; then
        chmod +x bin/tuic-server > /dev/null 2>&1
    fi

    echo -e "${green}Downloading and installing x-ui.sh script...${plain}"
    local xui_script_temp="/usr/bin/x-ui-temp.$$"
    rm -f "${xui_script_temp}"
    if [[ -s "${cm_stage}/x-ui/x-ui.sh" ]]; then
        cp "${cm_stage}/x-ui/x-ui.sh" "${xui_script_temp}" || _fail "ERROR: Cannot stage the release management script"
    elif ! download_release_asset "https://raw.githubusercontent.com/SawaMEN/3x-ui/${script_ref}/scripts/runtime/x-ui.sh" "${xui_script_temp}" &&
         ! download_release_asset "https://raw.githubusercontent.com/SawaMEN/3x-ui/${script_ref}/x-ui.sh" "${xui_script_temp}"; then
        rm -f "${xui_script_temp}"
        _fail "ERROR: Failed to download x-ui.sh script; the previous installation will be restored"
    fi
    if [[ ! -s "${xui_script_temp}" ]]; then
        rm -f "${xui_script_temp}"
        _fail "ERROR: Downloaded x-ui.sh script is empty, please be sure that your server can access GitHub"
    fi
    mv -f "${xui_script_temp}" /usr/bin/x-ui
    if [[ $? -ne 0 ]]; then
        rm -f "${xui_script_temp}"
        _fail "ERROR: Failed to install x-ui.sh script"
    fi

    chmod +x "${xui_folder}/x-ui.sh" > /dev/null 2>&1 || _fail "Cannot enable packaged management script"
    chmod +x /usr/bin/x-ui > /dev/null 2>&1 || _fail "Cannot enable installed management script"
    mkdir -p /var/log/x-ui > /dev/null 2>&1

    echo -e "${green}Changing owner...${plain}"
    chown -R root:root "${xui_folder}" > /dev/null 2>&1 || _fail "Cannot secure release installation ownership"

    if [ -f "${xui_folder}/bin/config.json" ]; then
        echo -e "${green}Changing on config file permissions...${plain}"
        chmod 640 "${xui_folder}/bin/config.json" > /dev/null 2>&1 || _fail "Cannot secure panel configuration permissions"
    fi

    report_update_progress "Применение миграции"
    core_migration_apply || _fail "Modified Sing-box migration failed; restoring previous installation"

    report_update_progress "Запуск обновлённой панели"
    if [[ $release == "alpine" ]]; then
        echo -e "${green}Installing staged startup unit x-ui.rc...${plain}"
        xui_rc_temp="/etc/init.d/x-ui.tmp.$$"
        rm -f "${xui_rc_temp}"
        if ! cp "${cm_stage}/x-ui/x-ui.rc" "${xui_rc_temp}"; then
            rm -f "${xui_rc_temp}"
            _fail "ERROR: Cannot install staged OpenRC startup script; restoring previous installation"
        fi
        if [[ ! -s "${xui_rc_temp}" ]]; then
            rm -f "${xui_rc_temp}"
            _fail "ERROR: Staged OpenRC startup script is empty; restoring previous installation"
        fi
        mv -f "${xui_rc_temp}" /etc/init.d/x-ui
        if [[ $? -ne 0 ]]; then
            rm -f "${xui_rc_temp}"
            _fail "ERROR: Failed to install startup unit x-ui.rc"
        fi
        chmod +x /etc/init.d/x-ui > /dev/null 2>&1
        chown root:root /etc/init.d/x-ui > /dev/null 2>&1
        rc-update add x-ui > /dev/null 2>&1 || _fail "Cannot enable x-ui OpenRC service"
        rc-service x-ui start > /dev/null 2>&1 || _fail "ERROR: Failed to start x-ui after update (OpenRC)"
    else
        echo -e "${green}Installing staged systemd unit...${plain}"
        _install_xui_service_unit "$cm_service_unit" false || _fail "Cannot install staged systemd unit"
        chown root:root "${xui_service}/x-ui.service" > /dev/null 2>&1
        chmod 644 "${xui_service}/x-ui.service" > /dev/null 2>&1
        systemctl daemon-reload > /dev/null 2>&1 || _fail "Cannot reload new x-ui service definition"
        systemctl enable x-ui > /dev/null 2>&1 || _fail "Cannot enable new x-ui service"
        if ! systemctl start x-ui > /dev/null 2>&1; then
            _fail "ERROR: Failed to start x-ui after update. Check: journalctl -u x-ui -n 100 --no-pager"
        fi
        sleep 1
        if ! systemctl is-active --quiet x-ui; then
            _fail "ERROR: x-ui service is not active after update. Check: journalctl -u x-ui -n 100 --no-pager"
        fi
    fi

    report_update_progress "Проверка запуска и завершение обновления"
    core_migration_commit || _fail "Updated panel did not start its modified Sing-box; restoring snapshot"
    if [[ $release != alpine && -f "${XUI_BIN_FOLDER:-$xui_folder/bin}/owner-core" ]]; then
        systemctl disable --now hiddify-core-update.timer 2>/dev/null || true
    elif [[ $release != alpine && -f "${xui_service}/hiddify-core-update.timer" ]]; then
        systemctl enable --now hiddify-core-update.timer 2>/dev/null ||             echo "Warning: Hiddify auto-update timer was not enabled" >&2
    fi
    if [[ -z "${cm_backup:-}" ]]; then config_after_update || _fail "Database migration failed; update did not complete"; fi

    # Stale partial downloads / migration helpers can survive a hard reboot.
    # Only remove our own *files* older than 48 hours after a verified update.
    # Never touch unverified x-ui-upgrade.* rollback snapshots or core binaries.
    while IFS= read -r -d '' stale_artifact; do
        rm -f -- "$stale_artifact" || true
    done < <(find "$install_parent" -maxdepth 1 -type f \( -name '.x-ui-download.*.tar.gz' -o -name '.core-migration.*' \) -mtime +1 -print0 2> /dev/null)

    # IP Limit relies on fail2ban; install + configure it now so the feature
    # works out of the box on update too (no-op when XUI_ENABLE_FAIL2BAN=false).
    # Never fatal.
    setup_fail2ban

    echo -e "${green}x-ui ${tag_version}${plain} updating finished, it is running now..."
    echo -e ""
    echo -e "┌───────────────────────────────────────────────────────┐
│  ${blue}x-ui control menu usages (subcommands):${plain}              │
│                                                       │
│  ${blue}x-ui${plain}              - Admin Management Script          │
│                                                       │
│  ${blue}x-ui start${plain}        - Start                            │
│  ${blue}x-ui stop${plain}         - Stop                             │
│  ${blue}x-ui restart${plain}      - Restart                          │
│  ${blue}x-ui status${plain}       - Current Status                   │
│  ${blue}x-ui settings${plain}     - Current Settings                 │
│  ${blue}x-ui enable${plain}       - Enable Autostart on OS Startup   │
│  ${blue}x-ui disable${plain}      - Disable Autostart on OS Startup  │
│  ${blue}x-ui log${plain}          - Check logs                       │
│  ${blue}x-ui banlog${plain}       - Check Fail2ban ban logs          │
│  ${blue}x-ui update${plain}       - Update                           │
│  ${blue}x-ui legacy${plain}       - Legacy version                   │
│  ${blue}x-ui install${plain}      - Install                          │
│  ${blue}x-ui uninstall${plain}    - Uninstall                        │
└───────────────────────────────────────────────────────┘"
}

echo -e "${green}Running...${plain}"
# Updating the panel must not upgrade the entire OS (notably pacman -Syu).
# Installed panels already have these dependencies; fail before any replacement
# if the host has since lost one of the required commands.
for required_command in curl tar gzip sha256sum flock; do
    _command_exists "$required_command" || _fail "Required command '$required_command' is missing; install it and retry the update"
done
update_x-ui "$1"

