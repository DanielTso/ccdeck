#!/bin/sh
set -eu

REPO="DanielTso/ccdeck"
INSTALL_DIR="${CCDECK_INSTALL_DIR:-$HOME/.local/bin}"

fail() {
	printf 'error: %s\n' "$1" >&2
	exit 1
}

fetch() {
	if command -v curl >/dev/null 2>&1; then
		curl --proto '=https' --proto-redir '=https' --tlsv1.2 -fsSL "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -qO- "$1"
	else
		fail "curl or wget is required"
	fi
}

download() {
	if command -v curl >/dev/null 2>&1; then
		curl --proto '=https' --proto-redir '=https' --tlsv1.2 -fsSL -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -qO "$2" "$1"
	else
		fail "curl or wget is required"
	fi
}

compute_sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	else
		fail "sha256sum or shasum is required"
	fi
}

detect_os() {
	case "$(uname -s)" in
		Linux) printf 'linux' ;;
		Darwin) printf 'darwin' ;;
		*) fail "unsupported operating system: $(uname -s)" ;;
	esac
}

detect_arch() {
	case "$(uname -m)" in
		x86_64|amd64) printf 'amd64' ;;
		aarch64|arm64) printf 'arm64' ;;
		*) fail "unsupported architecture: $(uname -m)" ;;
	esac
}

resolve_tag() {
	if [ -n "${CCDECK_VERSION:-}" ]; then
		printf 'v%s' "${CCDECK_VERSION#v}"
		return
	fi
	tag="$(fetch "https://api.github.com/repos/${REPO}/releases/latest" |
		tr ',' '\n' |
		sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' |
		head -n 1)"
	[ -n "$tag" ] || fail "failed to determine latest release tag from GitHub"
	printf '%s' "$tag"
}

validate_tag() {
	case "$1" in
		""|*..*|*[!ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-]*)
			fail "invalid release tag: $1"
			;;
	esac
}

os="$(detect_os)"
arch="$(detect_arch)"
tag="$(resolve_tag)"
validate_tag "$tag"
ver="${tag#v}"
[ -n "$ver" ] || fail "invalid release tag: $tag"

archive="ccdeck_${ver}_${os}_${arch}.tar.gz"
base_url="https://github.com/${REPO}/releases/download/${tag}"

tmp="$(mktemp -d)"
tmp_bin=""
cleanup() {
	[ -n "${tmp:-}" ] && rm -rf "$tmp"
	[ -n "${tmp_bin:-}" ] && rm -f "$tmp_bin"
	return 0
}
trap cleanup EXIT
trap 'trap - INT; cleanup; kill -INT $$' INT
trap 'trap - TERM; cleanup; kill -TERM $$' TERM

printf 'Downloading ccdeck %s (%s/%s)...\n' "$tag" "$os" "$arch"
download "${base_url}/${archive}" "${tmp}/${archive}"
download "${base_url}/checksums.txt" "${tmp}/checksums.txt"

expected_sum="$(awk -v file="$archive" '
	{
		name = $2
		sub(/^\*/, "", name)
		sub(/^\.\//, "", name)
		if (name == file) {
			print tolower($1)
			exit
		}
	}
' "${tmp}/checksums.txt")"
[ -n "$expected_sum" ] || fail "checksum entry for ${archive} not found in checksums.txt"

actual_sum="$(compute_sha256 "${tmp}/${archive}" | tr '[:upper:]' '[:lower:]')"
[ "$actual_sum" = "$expected_sum" ] || fail "checksum mismatch for ${archive}: got ${actual_sum}, want ${expected_sum}"

tar -xzf "${tmp}/${archive}" -C "$tmp" ccdeck
[ -f "${tmp}/ccdeck" ] && [ ! -L "${tmp}/ccdeck" ] || fail "archive ${archive} did not contain regular ccdeck binary"

mkdir -p "$INSTALL_DIR"
tmp_bin="$(mktemp "${INSTALL_DIR}/.ccdeck.tmp.XXXXXX")"
cp "${tmp}/ccdeck" "$tmp_bin"
chmod 755 "$tmp_bin"
mv -f "$tmp_bin" "${INSTALL_DIR}/ccdeck"
tmp_bin=""

installed_ver="$("${INSTALL_DIR}/ccdeck" version 2>/dev/null || printf 'ccdeck %s' "$tag")"
printf 'Installed %s to %s/ccdeck\n' "$installed_ver" "$INSTALL_DIR"

case ":${PATH:-}:" in
	*":${INSTALL_DIR}:"*) ;;
	*) printf 'Note: %s is not in your PATH.\n' "$INSTALL_DIR" ;;
esac
