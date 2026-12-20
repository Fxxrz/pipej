#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
dest=${1:-dist}
export GOTOOLCHAIN=local GOWORK=off GOENV=off GOFLAGS= CGO_ENABLED=0 GOOS=darwin GOAMD64=v1 GOARM64=v8.0
version=$(sed -nE 's/^go ([0-9]+\.[0-9]+\.[0-9]+)$/go\1/p' go.mod)
actual=$(go env GOVERSION)
if [ -z "$version" ] || [ "$version" != "$actual" ]; then
    printf 'pipej build: expected %s from go.mod, found %s\n' "$version" "$actual" >&2
    exit 1
fi

mkdir -p "$dest"
for arch in arm64 amd64; do
    GOARCH=$arch go build -mod=readonly -trimpath -buildvcs=false \
        -o "$dest/pipej-darwin-$arch" ./cmd/pipej
done

cd "$dest"
shasum -a 256 pipej-darwin-arm64 pipej-darwin-amd64 > SHA256SUMS
