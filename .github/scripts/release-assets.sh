#!/usr/bin/env bash
# Copies goreleaser's release files out of DIST into OUT under the asset
# names install.sh downloads, and fails if any is missing.
#
#   release-assets.sh DIST OUT
#
# With `formats: [binary]` goreleaser leaves each binary at its build path
# (dist/torus_linux_amd64_v1/torus) and records the asset name only in
# dist/artifacts.json, so the files are looked up there by name.
# checksums.txt.sigstore.json is copied when present (signed releases) and
# required when REQUIRE_SIGNATURE=1.
set -euo pipefail

dist="${1:?usage: release-assets.sh DIST OUT}"
out="${2:?usage: release-assets.sh DIST OUT}"
mkdir -p "$out"

names=(torus_linux_amd64 torus_linux_arm64 checksums.txt)
if [ "${REQUIRE_SIGNATURE:-0}" = 1 ] || [ -e "$dist/checksums.txt.sigstore.json" ]; then
	names+=(checksums.txt.sigstore.json)
fi

for name in "${names[@]}"; do
	path="$(jq -r --arg n "$name" '[.[] | select(.name == $n) | .path][0] // empty' "$dist/artifacts.json")"
	if [ -z "$path" ] && [ -e "$dist/$name" ]; then
		path="$dist/$name"
	fi
	if [ -z "$path" ] || [ ! -s "$path" ]; then
		echo "::error::release asset $name not found in $dist" >&2
		exit 1
	fi
	cp "$path" "$out/$name"
done

# checksums.txt must cover exactly the binaries staged above.
if command -v sha256sum >/dev/null; then sha=(sha256sum); else sha=(shasum -a 256); fi
(cd "$out" && "${sha[@]}" -c checksums.txt)
ls -l "$out"
