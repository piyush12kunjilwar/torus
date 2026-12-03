#!/bin/sh
# torus installer.
#
#   curl -fsSL https://torus.hyperbolic.ai/install.sh | sh -s -- bench --ui
#
# Downloads a pinned torus release, verifies its SHA-256 checksum (and its
# Sigstore signature when cosign is installed), installs it to
# ~/.local/bin, then runs it with any arguments given after "--".
#
# Inspect before running:  curl -fsSL https://torus.hyperbolic.ai/install.sh -o install.sh
#
# Environment:
#   TORUS_VERSION   release tag to install (default: latest)
#   TORUS_BASE_URL  where release assets live (default: GitHub releases)
#   TORUS_BIN_DIR   install directory (default: ~/.local/bin)
#   TORUS_SITE      results site torus talks to (default: the site that
#                   served this script)

set -eu

main() {
	repo="HyperbolicLabs/torus"
	version="${TORUS_VERSION:-latest}"
	bin_dir="${TORUS_BIN_DIR:-$HOME/.local/bin}"
	site="${TORUS_SITE:-https://torus.hyperbolic.ai}" # torus-server sets its own URL here

	case "$(uname -s)" in
	Linux) os=linux ;;
	*) fail "torus runs on Linux GPU hosts (got $(uname -s))" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) fail "unsupported architecture $(uname -m)" ;;
	esac

	if [ -n "${TORUS_BASE_URL:-}" ]; then
		base="$TORUS_BASE_URL"
	elif [ "$version" = latest ]; then
		base="https://github.com/$repo/releases/latest/download"
	else
		base="https://github.com/$repo/releases/download/$version"
	fi

	asset="torus_${os}_${arch}"
	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT

	log "downloading $asset"
	fetch "$base/$asset" "$tmp/$asset"
	fetch "$base/checksums.txt" "$tmp/checksums.txt"

	log "verifying checksum"
	(cd "$tmp" && grep " $asset\$" checksums.txt | sha256sum -c --quiet -) ||
		fail "checksum mismatch for $asset"

	if command -v cosign >/dev/null 2>&1 && fetch "$base/checksums.txt.sigstore.json" "$tmp/checksums.txt.sigstore.json" 2>/dev/null; then
		log "verifying signature"
		cosign verify-blob --bundle "$tmp/checksums.txt.sigstore.json" \
			--certificate-identity-regexp "^https://github.com/$repo/\\.github/workflows/release\\.ya?ml@refs/tags/" \
			--certificate-oidc-issuer https://token.actions.githubusercontent.com \
			"$tmp/checksums.txt" >/dev/null 2>&1 || fail "signature verification failed"
	else
		log "cosign not found; skipped signature check (checksum verified)"
	fi

	mkdir -p "$bin_dir"
	install -m 0755 "$tmp/$asset" "$bin_dir/torus"
	log "installed $("$bin_dir/torus" version)"

	if [ "$#" -gt 0 ]; then
		TORUS_ENDPOINT="${TORUS_ENDPOINT:-$site/v1/submissions}" exec "$bin_dir/torus" "$@"
	fi
	case ":$PATH:" in
	*":$bin_dir:"*) ;;
	*) log "add $bin_dir to your PATH" ;;
	esac
}

fetch() {
	curl -fsSL --proto '=https,file' --retry 3 -o "$2" "$1"
}

log() { printf 'torus: %s\n' "$*" >&2; }
fail() {
	log "error: $*"
	exit 1
}

# Wrapped in main so a truncated download never runs a partial script.
main "$@"
