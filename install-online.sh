#!/bin/bash
# Download and verify the pinned Stable release, then delegate installation.
set -euo pipefail

fail() { printf 'pipej download installer: %s\n' "$*" >&2; exit 1; }

usage() {
    /bin/cat <<'HELP'
Usage: bash install-online.sh [--prefix /absolute/user/directory]

Downloads and verifies pipej 0.1.0 for the native Mac architecture.
The default installation prefix is ~/.local.
HELP
}

safe_directory() {
    local path=$1 kind=$2 owner mode listing
    [[ -d $path && ! -L $path ]] || fail 'Unsafe temporary directory path.'
    read -r owner mode <<< "$(/usr/bin/stat -f '%u %p' "$path")"
    case $kind in
        ancestor)
            [[ $owner == 0 ]] && (( (8#$mode & 8#022) == 0 )) ||
                fail 'Unsafe temporary path ownership or permissions.' ;;
        temporary)
            [[ $owner == 0 ]] && (( (8#$mode & 8#7777) == 8#1777 )) ||
                fail 'The system temporary directory must be root-owned and sticky.' ;;
        private)
            [[ $owner == "$owner_uid" ]] && (( (8#$mode & 8#7777) == 8#700 )) ||
                fail 'Download directory must be private and user-owned.' ;;
    esac
    listing=$(/bin/ls -lde "$path") || fail 'Cannot inspect temporary path ACL.'
    local grants='^[[:space:]]*[0-9]+: .* allow '
    if [[ $kind != private ]]; then
        grants+='.*\b(write|append|delete|delete_child|add_file|add_subdirectory|writeattr|writeextattr|writesecurity|writeowner|chown)\b'
    fi
    if /usr/bin/grep -Eq "$grants" <<< "$listing"; then
        fail 'A filesystem ACL grants unsafe access to the download path.'
    else
        [[ $? == 1 ]] || fail 'Cannot inspect temporary path ACL.'
    fi
}

download() {
    local url=$1 file=$2 limit=$3 checksum=$4
    /usr/bin/curl --disable --fail --silent --show-error --location \
        --proto '=https' --proto-redir '=https' \
        --connect-timeout 15 --max-time 120 --max-filesize "$limit" \
        --output "$file" "$url/$file" || fail "Could not download $file."
    [[ -f $file && ! -L $file ]] && (( $(/usr/bin/stat -f '%z' "$file") <= limit )) ||
        fail "Invalid or oversized download: $file."
    printf '%s  %s\n' "$checksum" "$file" | /usr/bin/shasum -a 256 -c ||
        fail "SHA-256 verification failed: $file."
}

cleanup() {
    if [[ -n $unchecked ]]; then /bin/rmdir "$unchecked" || true; fi
    if [[ -n $scratch ]]; then /bin/rm -rf "$scratch"; fi
}

main() {
    scratch= unchecked=
    if [[ $# == 1 && ( $1 == --help || $1 == -h ) ]]; then
        usage
        return 0
    fi
    if (( $# )); then
        if [[ $# != 2 || $1 != --prefix || $2 != /* || $2 =~ [[:cntrl:]] ]]; then
            usage >&2
            exit 2
        fi
    fi

    export LC_ALL=C
    unset CDPATH
    umask 077
    [[ $(/usr/bin/uname -s) == Darwin ]] || fail 'macOS is required.'
    owner_uid=$(/usr/bin/id -u)
    [[ $owner_uid != 0 ]] || fail 'Run as your own user.'
    local product_version version_re='^([1-9][0-9]{0,2})(\.[0-9]+){0,2}$'
    product_version=$(SYSTEM_VERSION_COMPAT=0 /usr/bin/sw_vers -productVersion) || fail 'Cannot determine the macOS version.'
    [[ $product_version =~ $version_re ]] && (( BASH_REMATCH[1] >= 13 )) ||
        fail 'pipej requires macOS 13 (Ventura) or later.'

    local version=0.1.0 arch archive_sha
    case "$(/usr/bin/uname -m)" in
        arm64)
            arch=arm64
            archive_sha=5ca3a774560a3e8686094c0a1a66accec582b53d38eb29e71a50c3c620ad12d6 ;;
        x86_64)
            [[ $(/usr/sbin/sysctl -in sysctl.proc_translated 2>/dev/null || true) != 1 ]] ||
                fail 'Open a native terminal outside Rosetta.'
            arch=amd64
            archive_sha=acc8ab38c17462ebc4f01a956656aee889c2ee42e1a3aa02a3f6ffbce0f6cdd6 ;;
        *) fail 'Unsupported Mac architecture.' ;;
    esac
    local installer_sha=33c53fa3f7a9b6dbad9406dfd375a2d105155cb0a789410860da23a30f9e39cf
    local url="https://github.com/Fxxrz/pipej/releases/download/v$version"
    local archive="pipej-$version-darwin-$arch.tar.gz"

    safe_directory /private ancestor
    safe_directory /private/tmp temporary
    unchecked=$(/usr/bin/mktemp -d /private/tmp/pipej-online.XXXXXXXX)
    trap cleanup EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    safe_directory "$unchecked" private
    scratch=$unchecked
    unchecked=
    cd "$scratch"

    download "$url" install.sh 65536 "$installer_sha"
    download "$url" "$archive" 33554432 "$archive_sha"
    # Preserve the caller's PATH for the existing installer, which checks for
    # foreign pipej installations (including Homebrew) before activation.
    /bin/bash ./install.sh install --archive "$archive" --sha256 "$archive_sha" --version "$version" "$@"
}

# Define the entire installer before processing a piped invocation.
main "$@"
