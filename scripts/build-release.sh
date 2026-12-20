#!/bin/bash
set -euo pipefail

fail() { printf 'pipej package: %s\n' "$*" >&2; exit 1; }
[[ $# == 1 && -n $1 ]] || fail 'Usage: scripts/build-release.sh OUTPUT-DIRECTORY'
output=$1
[[ $output == /* ]] || output=$PWD/$output
cd "$(dirname "$0")/.."
project=$(pwd -P)
export LC_ALL=C TZ=UTC GOTOOLCHAIN=local GOWORK=off GOENV=off GOFLAGS= COPYFILE_DISABLE=1
umask 077

[[ ! -e $output && ! -L $output ]] || fail 'Choose a new output directory.'
# Run the packager from a checkout. Only the committed source becomes a build input.
root=$(git rev-parse --show-toplevel 2>/dev/null) || fail 'Build from a pipej Git checkout with a reviewed HEAD commit.'
[[ $(cd "$root" && pwd -P) == "$project" ]] || fail 'Build from the root of the pipej Git checkout.'
commit=$(git rev-parse --verify HEAD)
working=$(mktemp -d /private/tmp/pipej-package.XXXXXXXX)
trap 'rm -rf "$working"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir "$working/packages" "$working/source"
git archive --format=tar "$commit" | tar -xf - -C "$working/source"
cd "$working/source"
project=$PWD

number='(0|[1-9][0-9]{0,5})'
release_version="^${number}\\.${number}\\.${number}(-dev\\.[1-9][0-9]{0,5})?$"
version=$(sed -nE 's/^[[:space:]]*version = "([^"]+)"$/\1/p' cmd/pipej/main.go)
[[ $version =~ $release_version ]] || fail 'Cannot identify the version in the committed CLI.'
/bin/sh scripts/build-macos.sh "$working/bin"
go_license=$(go env GOROOT)/LICENSE
paho=$(go list -mod=readonly -m -f '{{.Dir}}' github.com/eclipse/paho.golang)
[[ -f $go_license && -n $paho && -f $paho/LICENSE ]] || fail 'Missing the pinned dependency notices.'

payload=(LICENSE LICENSE-Go LICENSE-Paho-EDL LICENSE-Paho-EPL NOTICE-Paho VERSION pipej)
for arch in arm64 amd64; do
    stage=$working/$arch
    mkdir "$stage"
    install -m 755 "$working/bin/pipej-darwin-$arch" "$stage/pipej"
    install -m 644 "$project/LICENSE" "$stage/LICENSE"
    install -m 644 "$go_license" "$stage/LICENSE-Go"
    install -m 644 "$project/licenses/edl-v10" "$stage/LICENSE-Paho-EDL"
    install -m 644 "$project/licenses/epl-v20" "$stage/LICENSE-Paho-EPL"
    install -m 644 "$paho/LICENSE" "$stage/NOTICE-Paho"
    printf '%s\n' "$version" > "$stage/VERSION"
    chmod 644 "$stage/VERSION"
    file="pipej-$version-darwin-$arch.tar.gz"
    (
        cd "$stage"
        touch -t 200001010000 "${payload[@]}"
        tar --format ustar --uid 0 --gid 0 --uname root --gname wheel --no-xattrs --no-acls --no-fflags \
            -cf - "${payload[@]}" | gzip -n > "$working/packages/$file"
    )
done
(
    cd "$working/packages"
    install -m 755 "$project/install.sh" install.sh
    shasum -a 256 "pipej-$version-darwin-arm64.tar.gz" "pipej-$version-darwin-amd64.tar.gz" install.sh > SHA256SUMS
)
mkdir "$output"
cp -p "$working/packages/"* "$output/"
printf 'Built and hashed pipej %s from %s in %s\n' "$version" "$commit" "$output"
