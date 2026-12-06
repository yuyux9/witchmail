#!/usr/bin/env bash
#
# witchmail installer
#   curl -fsSL https://raw.githubusercontent.com/yuyux9/witchmail/main/install.sh | bash
#   ... | bash -s -- --source  # force a source build (installs Go if needed)
#
# Deliberately POSIX: `sh` on Debian/Ubuntu is dash, which has no
# `set -o pipefail`. Keep this file free of bashisms so `| sh` also works.
set -eu

REPO="yuyux9/witchmail"
BIN_DIR="${WITCHMAIL_BIN_DIR:-$HOME/.local/bin}"
FORCE_SOURCE=0
[ "${1:-}" = "--source" ] && FORCE_SOURCE=1

say() { printf '\033[36m==>\033[0m %s\n' "$*"; }
die() { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }

need() { command -v "$1" >/dev/null 2>&1 || die "$1 is required"; }
need uname

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$os" in
	linux|darwin) ;;
	msys*|mingw*|cygwin*) os="windows" ;;
	*) die "unsupported OS: $os" ;;
esac

arch="$(uname -m)"
case "$arch" in
	x86_64|amd64) arch="amd64" ;;
	aarch64|arm64) arch="arm64" ;;
	*) die "unsupported architecture: $arch" ;;
esac

ext=""
[ "$os" = "windows" ] && ext=".exe"

install_from_release() {
	command -v curl >/dev/null 2>&1 || return 1
	asset="witchmail-${os}-${arch}${ext}"
	url="https://github.com/${REPO}/releases/latest/download/${asset}"
	say "downloading ${asset}"
	mkdir -p "$BIN_DIR"
	if curl -fsSL "$url" -o "${BIN_DIR}/witchmail${ext}"; then
		chmod +x "${BIN_DIR}/witchmail${ext}" 2>/dev/null || true
		return 0
	fi
	return 1
}

install_go() {
	command -v curl >/dev/null 2>&1 || die "curl is required to install Go"
	say "Go not found, installing the latest toolchain to \$HOME/.local/go"
	go_version="$(curl -fsSL "https://go.dev/VERSION?m=text" | head -n 1)"
	[ -n "$go_version" ] || die "could not resolve the latest Go version"

	mkdir -p "$HOME/.local"
	case "$os" in
		linux|darwin)
			need tar
			tmp_go="$(mktemp -d)"
			curl -fsSL "https://go.dev/dl/${go_version}.${os}-${arch}.tar.gz" \
				-o "${tmp_go}/go.tar.gz" || die "failed to download Go"
			tar -xzf "${tmp_go}/go.tar.gz" -C "$HOME/.local"
			rm -rf "$tmp_go"
			;;
		windows)
			need unzip
			tmp="$(mktemp -d)"
			curl -fsSL "https://go.dev/dl/${go_version}.windows-${arch}.zip" -o "${tmp}/go.zip"
			unzip -q "${tmp}/go.zip" -d "$HOME/.local"
			rm -rf "$tmp"
			;;
	esac
	export PATH="$HOME/.local/go/bin:$PATH"
	go version >/dev/null 2>&1 || die "Go installation failed"
}

build_from_source() {
	say "building witchmail from source"
	command -v go >/dev/null 2>&1 || install_go
	need git

	src="$(pwd)"
	if ! { [ -f go.mod ] && grep -q '^module github.com/yuyux9/witchmail$' go.mod 2>/dev/null; }; then
		src="$(mktemp -d)/witchmail"
		say "cloning ${REPO}"
		git clone --depth 1 "https://github.com/${REPO}.git" "$src" >/dev/null 2>&1
	fi

	mkdir -p "$BIN_DIR"
	(cd "$src" && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${BIN_DIR}/witchmail${ext}" .)
}

if [ "$FORCE_SOURCE" -eq 0 ] && install_from_release; then
	say "installed ${BIN_DIR}/witchmail${ext}"
else
	[ "$FORCE_SOURCE" -eq 0 ] && say "release binary unavailable, falling back to source"
	build_from_source
	say "built ${BIN_DIR}/witchmail${ext}"
fi

case ":$PATH:" in
	*":$BIN_DIR:"*) ;;
	*) say "add this to your shell profile: export PATH=\"$BIN_DIR:\$PATH\"" ;;
esac
say "run: witchmail -listen 127.0.0.1:7777"
