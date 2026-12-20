#!/bin/bash
set -euo pipefail

fail() { printf 'pipej installer: %s\n' "$*" >&2; exit 1; }

require_supported_macos() {
    local version_re='^([1-9][0-9]{0,2})(\.[0-9]+){0,2}$'
    [[ $1 =~ $version_re ]] || fail 'Cannot determine the macOS version.'
    (( BASH_REMATCH[1] >= 13 )) || fail 'pipej requires macOS 13 (Ventura) or later.'
}

usage() {
    cat <<'HELP'
Usage:
  bash install.sh install --archive FILE --sha256 HASH --version VERSION [--prefix DIR]
  bash install.sh rollback --version VERSION [--prefix DIR]
  bash install.sh uninstall [--prefix DIR]

Default prefix: ~/.local. Use the SHA-256 from a trusted release record.
HELP
}

case "${1:-}" in
    -h|--help) usage; exit 0 ;;
    install|rollback|uninstall) action=$1; shift ;;
    *) usage >&2; exit 2 ;;
esac

search_path=$PATH
export PATH=/usr/bin:/bin:/usr/sbin:/sbin LC_ALL=C
unset CDPATH
umask 077
[[ $(uname -s) == Darwin ]] || fail 'macOS is required.'
if [[ $action != uninstall ]]; then
    product_version=$(SYSTEM_VERSION_COMPAT=0 sw_vers -productVersion) || fail 'Cannot determine the macOS version.'
    require_supported_macos "$product_version"
fi
owner_uid=$(id -u)
[[ $owner_uid != 0 ]] || fail 'Run as your own user.'
case "$(uname -m)" in
    arm64) magic=cffaedfe0c000001 ;;
    x86_64)
        [[ $(sysctl -in sysctl.proc_translated 2>/dev/null || true) != 1 ]] || fail 'Open a native terminal outside Rosetta.'
        magic=cffaedfe07000001 ;;
    *) fail 'Unsupported Mac architecture.' ;;
esac

prefix=${HOME:?}/.local
archive= checksum= version=
while (( $# )); do
    (( $# >= 2 )) && [[ -n $2 ]] || fail 'Every option requires a value.'
    case "$1" in
        --prefix) prefix=$2 ;;
        --archive) archive=$2 ;;
        --sha256) checksum=$2 ;;
        --version) version=$2 ;;
        *) fail 'Unknown option.' ;;
    esac
    shift 2
done

number='(0|[1-9][0-9]{0,5})'
release_version="^${number}\\.${number}\\.${number}(-dev\\.[1-9][0-9]{0,5})?$"
valid_version() { [[ $1 =~ $release_version ]]; }

case "$action" in
    install)
        valid_version "$version" && [[ -n $archive && $checksum =~ ^[[:xdigit:]]{64}$ ]] ||
            fail 'Install requires a pinned version, archive and SHA-256.' ;;
    rollback)
        valid_version "$version" && [[ -z $archive && -z $checksum ]] ||
            fail 'Rollback requires the version of a retained release.' ;;
    uninstall)
        [[ -z $archive && -z $checksum && -z $version ]] || fail 'Uninstall accepts only --prefix.' ;;
esac

prefix=${prefix%/}
case "$prefix/" in
    /*//|*//*|*/./*|*/../*|/opt/homebrew/*|/usr/local/*|*/Cellar/*) fail 'Choose a separate absolute user prefix.' ;;
    /*) [[ -n $prefix && ! $prefix =~ [[:cntrl:]] ]] || fail 'Invalid prefix.' ;;
    *) fail 'An absolute prefix is required.' ;;
esac
root=$prefix/share/pipej
releases=$root/releases
command_path=$prefix/bin/pipej
marker=$root/.pipej-direct-v1
# Earlier previews shipped without the product license. Determine the exact
# inventory from the validated version, never from the archive contents.
select_payload() {
    payload=(LICENSE-Go LICENSE-Paho-EDL LICENSE-Paho-EPL NOTICE-Paho VERSION pipej)
    case $1 in
        0.1.0-dev.[1-9]|0.1.0-dev.1[0-2]) ;;
        *) payload=(LICENSE "${payload[@]}") ;;
    esac
}
max_bytes=33554432
scratch= unchecked_scratch= pending= lock= link_dir=
cleanup() {
    if [[ -n $link_dir ]]; then rm -f "$link_dir/pipej"; rmdir "$link_dir" || true; fi
    if [[ -n $pending ]]; then rm -rf "$pending"; fi
    if [[ -n $lock ]]; then rmdir "$lock" || true; fi
    if [[ -n $scratch ]]; then rm -rf "$scratch"; fi
    if [[ -n $unchecked_scratch ]]; then rmdir "$unchecked_scratch" || true; fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

safe_acl() {
    local listing grants='^[[:space:]]*[0-9]+: .* allow '
    listing=$(ls -lde "$1") || fail 'Cannot inspect filesystem access rights.'
    if [[ ${2:-} != private ]]; then
        grants+='.*\b(write|append|delete|delete_child|add_file|add_subdirectory|writeattr|writeextattr|writesecurity|writeowner|chown)\b'
    fi
    if grep -Eq "$grants" <<< "$listing"; then
        fail 'A filesystem ACL grants unsafe access to an installation path.'
    else
        [[ $? == 1 ]] || fail 'Cannot inspect filesystem access rights.'
    fi
}

safe_dir() {
    local dir=$1 owner mode
    [[ -d $dir && ! -L $dir ]] || fail 'Installation directory is missing or is a link.'
    read -r owner mode <<< "$(stat -f '%u %p' "$dir")"
    if [[ $dir == /private/tmp && $2 == ancestor && $owner == 0 ]] && (( (8#$mode & 8#7777) == 8#1777 )); then
        safe_acl "$dir"
        return
    fi
    [[ $owner == "$owner_uid" || ( $2 == ancestor && $owner == 0 ) ]] &&
        (( (8#$mode & 8#022) == 0 )) || fail 'Unsafe directory ownership or permissions.'
    if [[ $2 == private ]]; then
        (( (8#$mode & 8#7777) == 8#700 )) || fail 'The temporary installation directory must have mode 0700.'
    fi
    safe_acl "$dir" "$2"
}

prepare_path() {
    local path=$1 operation=$2 node= component
    local -a parts
    IFS=/ read -ra parts <<< "${path#/}"
    for component in "${parts[@]}"; do
        node=$node/$component
        if [[ ! -e $node && ! -L $node ]]; then
            [[ $operation == create ]] || fail 'Managed installation was not found.'
            mkdir -m 700 "$node" || fail 'Cannot create private installation directory.'
        fi
        if [[ $node == "$path" ]]; then safe_dir "$node" owned; else safe_dir "$node" ancestor; fi
    done
}

safe_file() {
    local path=$1 owner mode links
    [[ -f $path && ! -L $path ]] || fail 'Unexpected file or link in the managed installation.'
    read -r owner mode links <<< "$(stat -f '%u %p %l' "$path")"
    [[ $owner == "$owner_uid" && $links == 1 ]] &&
        (( (8#$mode & 8#7022) == 0 )) || fail 'Unsafe managed file ownership or permissions.'
    safe_acl "$path"
}

manifest() { ( cd "$1"; shasum -a 256 "${payload[@]}" ); }

smoke() {
    local dir=$1 desired=$2 actual prefix_bytes
    prefix_bytes=$(od -An -N8 -tx1 "$dir/pipej" | tr -d '[:space:]')
    [[ $prefix_bytes == "$magic" ]] || fail 'The package executable does not match the native Mac architecture.'
    [[ $(cat "$dir/VERSION") == "$desired" ]] || fail 'The package version does not match.'
    mkdir -p "$scratch/home"
    actual=$(env -i HOME="$scratch/home" PATH=/usr/bin:/bin "$dir/pipej" version) ||
        fail 'The candidate executable failed its version check.'
    [[ $actual == "$desired" ]] || fail 'The executable version does not match.'
}

validate_archive() {
    local file
    local -a payload
    select_payload "$version"
    [[ -f $archive && ! -L $archive ]] || fail 'Use a regular archive file.'
    (( $(stat -f '%z' "$archive") <= max_bytes )) || fail 'Compressed archive exceeds the size limit.'
    head -c "$((max_bytes+1))" < "$archive" > "$scratch/packed"
    (( $(stat -f '%z' "$scratch/packed") <= max_bytes )) || fail 'Compressed archive exceeds the size limit.'
    checksum=$(printf '%s' "$checksum" | tr '[:upper:]' '[:lower:]')
    [[ $(shasum -a 256 < "$scratch/packed" | cut -d' ' -f1) == "$checksum" ]] ||
        fail 'Archive SHA-256 does not match.'
    if ! gzip -dc "$scratch/packed" | head -c "$((max_bytes+1))" > "$scratch/archive.tar"; then
        fail 'Invalid or oversize compressed archive.'
    fi
    (( $(stat -f '%z' "$scratch/archive.tar") <= max_bytes )) || fail 'Unpacked archive exceeds the size limit.'
    printf '%s\n' "${payload[@]}" > "$scratch/expected"
    tar -tf "$scratch/archive.tar" | sort > "$scratch/members"
    cmp -s "$scratch/expected" "$scratch/members" || fail 'Unexpected, missing or duplicate archive entries.'
    tar -tvf "$scratch/archive.tar" | awk -v limit="$max_bytes" '
        substr($1, 1, 1) != "-" || $5 !~ /^[0-9]+$/ || $5 <= 0 ||
        $5 > ($NF == "pipej" ? limit : 131072) {bad=1}
        END {exit bad}
    ' || fail 'The archive contains a non-regular or oversize entry.'
    mkdir "$scratch/payload"
    for file in "${payload[@]}"; do
        tar -xOf "$scratch/archive.tar" "$file" > "$scratch/payload/$file"
        [[ -s $scratch/payload/$file ]] || fail 'The archive contains an empty file.'
    done
    chmod 755 "$scratch/payload/pipej"
    smoke "$scratch/payload" "$version"
    manifest "$scratch/payload" > "$scratch/payload/SHA256SUMS"
}

verify_release() {
    local dir=$1 desired=$2 file actual
    local -a payload
    select_payload "$desired"
    safe_dir "$dir" owned
    actual=$(cd "$dir"; printf '%s\n' * | sort)
    [[ $actual == "$(printf '%s\n' "${payload[@]}" SHA256SUMS | sort)" ]] ||
        fail 'Unexpected files in a retained release.'
    for file in "${payload[@]}" SHA256SUMS; do safe_file "$dir/$file"; done
    manifest "$dir" > "$scratch/checksums"
    cmp -s "$dir/SHA256SUMS" "$scratch/checksums" || fail 'A retained release has changed.'
    [[ $(cat "$dir/VERSION") == "$desired" ]] || fail 'Retained release metadata does not match.'
}

version_key() {
    local major minor patch channel iteration stable=1
    IFS=.- read -r major minor patch channel iteration <<< "$1"
    if [[ $channel == dev ]]; then stable=0; fi
    printf '%06d%06d%06d%d%06d' "$major" "$minor" "$patch" "$stable" "${iteration:-0}"
}

# Check the system temporary path before creating a private scratch directory.
safe_dir /private ancestor
safe_dir /private/tmp ancestor
unchecked_scratch=$(mktemp -d /private/tmp/pipej-install.XXXXXXXX)
safe_dir "$unchecked_scratch" private
scratch=$unchecked_scratch
unchecked_scratch=

shopt -s dotglob nullglob
if [[ $action == install ]]; then
    existing=$(PATH=$search_path type -P pipej || true)
    [[ -z $existing || $existing == "$command_path" ]] ||
        fail 'A different pipej is already on PATH. Use its own package manager or a separate shell.'
    validate_archive
    prepare_path "$root" create
    prepare_path "$prefix/bin" create
else
    prepare_path "$root" require
    prepare_path "$prefix/bin" require
fi

candidate_lock=$root/.install.lock
mkdir "$candidate_lock" || fail 'Another installer is active or left a lock. Inspect it before retrying.'
lock=$candidate_lock
if [[ ! -e $marker && ! -L $marker ]]; then
    entries=("$root"/*)
    [[ $action == install && ${#entries[@]} == 1 && ${entries[0]} == "$lock" &&
       ! -e $command_path && ! -L $command_path ]] || fail 'Refusing to adopt an existing installation.'
    printf '%s\n' pipej-direct-v1 > "$marker"
fi
safe_file "$marker"
[[ $(cat "$marker") == pipej-direct-v1 ]] || fail 'Installation is owned by a different manager.'
if [[ $action == install ]]; then prepare_path "$releases" create; else safe_dir "$releases" owned; fi

active=
if [[ -e $command_path || -L $command_path ]]; then
    [[ -L $command_path && $(stat -f '%u' "$command_path") == "$owner_uid" ]] || fail 'Refusing to replace an unmanaged command.'
    target=$(readlink "$command_path")
    active=${target#../share/pipej/releases/}
    active=${active%/pipej}
    valid_version "$active" && [[ $target == "../share/pipej/releases/$active/pipej" ]] ||
        fail 'The command points outside the managed installation.'
    verify_release "$releases/$active" "$active"
fi

if [[ $action == uninstall ]]; then
    entries=("$root"/*)
    [[ ${#entries[@]} == 3 ]] || fail 'Unexpected files in the installation directory.'
    installed=("$releases"/*)
    for dir in "${installed[@]}"; do
        release=${dir##*/}
        valid_version "$release" || fail 'Unexpected retained release directory.'
        verify_release "$dir" "$release"
    done
    if [[ -n $active ]]; then rm "$command_path"; fi
    # Detach the complete verified installation before deleting its known files.
    retired=$(mktemp -d "$prefix/share/.pipej-uninstall.XXXXXXXX")
    mv "$root" "$retired/pipej"
    lock=$retired/pipej/.install.lock
    for dir in "${installed[@]}"; do
        dir=$retired/pipej/releases/${dir##*/}
        select_payload "${dir##*/}"
        for file in "${payload[@]}" SHA256SUMS; do rm "$dir/$file"; done
        rmdir "$dir"
    done
    rmdir "$retired/pipej/releases"
    rm "$retired/pipej/.pipej-direct-v1"
    rmdir "$lock"
    lock=
    rmdir "$retired/pipej" "$retired"
    printf 'Removed the direct installation of pipej. Profiles and credentials are kept.\n'
    exit 0
fi

destination=$releases/$version
if [[ $action == rollback ]]; then
    [[ -n $active ]] || fail 'No active direct installation to roll back.'
    verify_release "$destination" "$version"
    smoke "$destination" "$version"
else
    if [[ -n $active ]]; then
        next_key=$(version_key "$version")
        active_key=$(version_key "$active")
        [[ $next_key < $active_key ]] && fail 'Use an explicit rollback to activate an older retained release.'
    fi
    if [[ -e $destination || -L $destination ]]; then
        verify_release "$destination" "$version"
        cmp -s "$destination/SHA256SUMS" "$scratch/payload/SHA256SUMS" ||
            fail 'This version already exists with different contents.'
    else
        pending=$(mktemp -d "$releases/.install.XXXXXXXX")
        cp -p "$scratch/payload/"* "$pending/"
        mv "$pending" "$destination"
        pending=
    fi
fi
link_dir=$(mktemp -d "$prefix/bin/.pipej-link.XXXXXXXX")
ln -s "../share/pipej/releases/$version/pipej" "$link_dir/pipej"
# BSD mv treats a symlink destination as a file with -h.
mv -fh "$link_dir/pipej" "$command_path"
printf 'Active pipej %s at %s\n' "$version" "$command_path"
