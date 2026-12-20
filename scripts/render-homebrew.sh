#!/bin/bash
set -euo pipefail

fail() { printf 'pipej formula: %s\n' "$*" >&2; exit 1; }
[[ $# == 4 ]] || fail 'Usage: scripts/render-homebrew.sh VERSION PACKAGE-DIRECTORY HTTPS-HOMEPAGE HTTPS-RELEASE-DIRECTORY'
version=$1
packages=$2
homepage=${3%/}
release=${4%/}
export LC_ALL=C
number='(0|[1-9][0-9]{0,5})'
release_version="^${number}\\.${number}\\.${number}(-dev\\.[1-9][0-9]{0,5})?$"
https='^https://[a-zA-Z0-9]([a-zA-Z0-9.-]*[a-zA-Z0-9])?(/[a-zA-Z0-9._/-]*)?$'
[[ $version =~ $release_version && $homepage =~ $https && $release =~ $https ]] ||
    fail 'Use an exact version and plain HTTPS URLs.'
case "$homepage/$release/" in *'/../'*|*'/./'*) fail 'Use canonical HTTPS paths.' ;; esac
case $version in
    0.1.0-dev.[1-9]|0.1.0-dev.1[0-2]) fail 'The formula requires licensed packages from 0.1.0-dev.13 onward. Use the direct installer for older previews.' ;;
esac

digest() {
    local file=$packages/pipej-$version-darwin-$1.tar.gz
    [[ -f $file && ! -L $file ]] || fail 'Missing a regular release archive.'
    shasum -a 256 < "$file" | cut -d' ' -f1
}
arm=$(digest arm64)
intel=$(digest amd64)

cat <<FORMULA
require "shellwords"

class Pipej < Formula
  desc "Bridge local JSONL telemetry to MQTT and Home Assistant"
  homepage "$homepage"
  version "$version"
  license "MIT"

  depends_on macos: :ventura

  on_arm do
    url "$release/pipej-$version-darwin-arm64.tar.gz"
    sha256 "$arm"
  end
  on_intel do
    url "$release/pipej-$version-darwin-amd64.tar.gz"
    sha256 "$intel"
  end

  def install
    bin.install "pipej"
    pkgshare.install "LICENSE", "LICENSE-Go", "LICENSE-Paho-EDL", "LICENSE-Paho-EPL", "NOTICE-Paho"
  end

  test do
    executable = (bin/"pipej").to_s.shellescape
    assert_equal version.to_s, shell_output("#{executable} version").strip
    assert_match "Usage: pipej", shell_output("#{executable} --help 2>&1")
  end
end
FORMULA
