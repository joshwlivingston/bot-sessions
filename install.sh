#!/bin/sh
# Installs the newest bot-sessions release on Linux or macOS.
# Usage: curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | sh
# To install a named release, such as a pre-release, set BOT_SESSIONS_VERSION:
#   curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | BOT_SESSIONS_VERSION=v0.1.0-alpha sh
set -eu

releases="${BOT_SESSIONS_RELEASES_URL:-https://github.com/joshwlivingston/bot-sessions/releases}"
dir="${BOT_SESSIONS_INSTALL_DIR:-/usr/local/bin}"

fail() {
	echo "bot-sessions install: $*" >&2
	exit 1
}

# <releases>/latest skips pre-releases. The release feed lists every release,
# newest first, so its first tag is the newest pre-release.
no_release() {
	pre=$(curl -fsSL "$releases.atom" 2>/dev/null | grep -o '/releases/tag/[^"/]*"' | head -n 1 | sed 's|/releases/tag/||; s|"$||') || pre=""
	[ -n "$pre" ] || fail "no release found at $releases"
	fail "$releases has only pre-releases. To install the newest, $pre, run:
  curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | BOT_SESSIONS_VERSION=$pre sh"
}

command -v curl >/dev/null 2>&1 || fail "curl is missing; install curl and run this again"

case "$(uname -s)" in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) fail "unsupported operating system: $(uname -s)" ;;
esac
case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) fail "unsupported architecture: $(uname -m)" ;;
esac

if [ -n "${BOT_SESSIONS_VERSION:-}" ]; then
	tag=$BOT_SESSIONS_VERSION
else
	# GitHub redirects <releases>/latest to <releases>/tag/<tag>. Without -f, curl
	# succeeds on an HTTP error and prints its status code.
	out=$(curl -sSL -o /dev/null -w '%{http_code} %{url_effective}' "$releases/latest") || fail "could not reach $releases/latest"
	code=${out%% *}
	url=${out#* }
	case "$code" in
	2?? | 404) ;;
	*) fail "$releases/latest returned HTTP $code" ;;
	esac
	case "$url" in
	*/tag/*) tag=${url##*/tag/} ;;
	*) no_release ;;
	esac
fi
archive="bot-sessions_${tag#v}_${os}_${arch}.tar.gz"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
echo "Downloading bot-sessions $tag for $os/$arch"
curl -fsSL -o "$tmp/$archive" "$releases/download/$tag/$archive" || fail "could not download $releases/download/$tag/$archive"
curl -fsSL -o "$tmp/checksums.txt" "$releases/download/$tag/checksums.txt" || fail "could not download $releases/download/$tag/checksums.txt"

want=$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")
[ -n "$want" ] || fail "checksums.txt lacks $archive"
if command -v sha256sum >/dev/null 2>&1; then
	got=$(sha256sum "$tmp/$archive" | awk '{ print $1 }')
else
	got=$(shasum -a 256 "$tmp/$archive" | awk '{ print $1 }')
fi
[ "$got" = "$want" ] || fail "checksum mismatch for $archive: got $got, want $want"

tar -xzf "$tmp/$archive" -C "$tmp" bot-sessions
existing="$dir"
while [ ! -e "$existing" ]; do existing=$(dirname "$existing"); done
sudo=""
if [ ! -w "$existing" ] && [ "$(id -u)" != 0 ]; then
	command -v sudo >/dev/null 2>&1 || fail "$dir is not writable; set BOT_SESSIONS_INSTALL_DIR to a folder you can write to"
	sudo=sudo
	echo "$dir is not writable; installing with sudo"
fi
$sudo mkdir -p "$dir"
$sudo install -m 755 "$tmp/bot-sessions" "$dir/bot-sessions"
echo "Installed bot-sessions $tag to $dir/bot-sessions"

case ":$PATH:" in
*":$dir:"*) ;;
*) echo "$dir is not on PATH; add it to run bot-sessions" ;;
esac
