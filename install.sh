#!/bin/sh
# teamx installer: downloads a release, verifies its sha256, installs the binary
# without sudo and wires every agent found on PATH (claude, codex, hermes).
#
#   curl -fsSL https://raw.githubusercontent.com/enyonee/teamx/main/install.sh \
#     | TEAMX_URL=https://your-teamx-server sh
#
# Environment:
#   TEAMX_URL            server URL saved into the agent config (required)
#   TEAMX_VERSION        release tag, e.g. v0.1.0 (default: latest)
#   TEAMX_BIN_DIR        install directory (default: $HOME/.local/bin)
#   TEAMX_DOWNLOAD_BASE  override the download base URL (testing, mirrors)
set -eu

REPO="enyonee/teamx"

die() { printf 'teamx install: %s\n' "$*" >&2; exit 1; }
say() { printf 'teamx install: %s\n' "$*"; }

[ -n "${TEAMX_URL:-}" ] || die "TEAMX_URL is required: TEAMX_URL=https://your-server sh install.sh"
[ -n "${HOME:-}" ] || die "HOME is not set"

command -v curl >/dev/null 2>&1 || die "curl is required"
command -v tar >/dev/null 2>&1 || die "tar is required"
if command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
  die "sha256sum or shasum is required"
fi

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  MINGW* | MSYS* | CYGWIN*) die "on Windows use PowerShell: \$env:TEAMX_URL='$TEAMX_URL'; irm https://raw.githubusercontent.com/$REPO/main/install.ps1 | iex" ;;
  *) die "unsupported OS: $(uname -s) (linux and darwin only)" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) die "unsupported architecture: $(uname -m)" ;;
esac

ver="${TEAMX_VERSION:-}"
if [ -z "$ver" ]; then
  ver="$(curl -fsSL -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest")" \
    || die "cannot determine the latest release"
  ver="${ver##*/}"
  case "$ver" in v*) ;; *) die "no release found for $REPO" ;; esac
fi

base="${TEAMX_DOWNLOAD_BASE:-https://github.com/$REPO/releases/download/$ver}"
archive="teamx_${ver}_${os}_${arch}.tar.gz"
bindir="${TEAMX_BIN_DIR:-$HOME/.local/bin}"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT INT TERM

say "downloading $archive"
curl -fsSL -o "$tmp/$archive" "$base/$archive" || die "download failed: $base/$archive"
curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt" || die "download failed: $base/checksums.txt"

want="$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")"
[ -n "$want" ] || die "$archive is not listed in checksums.txt"
got="$(sha256 "$tmp/$archive")"
[ "$want" = "$got" ] || die "sha256 mismatch for $archive (expected $want, got $got)"
say "sha256 ok"

tar -xzf "$tmp/$archive" -C "$tmp" teamx || die "cannot unpack $archive"
mkdir -p "$bindir" || die "cannot create $bindir"
cp "$tmp/teamx" "$bindir/teamx.new" || die "cannot write to $bindir"
chmod 755 "$bindir/teamx.new"
mv -f "$bindir/teamx.new" "$bindir/teamx" || die "cannot write to $bindir"
say "installed $("$bindir/teamx" version) to $bindir/teamx"

found=0
for agent in claude codex hermes; do
  if command -v "$agent" >/dev/null 2>&1; then
    found=1
    say "wiring $agent"
    "$bindir/teamx" install --agent "$agent" --url "$TEAMX_URL" || say "warning: teamx install --agent $agent failed"
  fi
done
[ "$found" = 1 ] || say "no agent (claude, codex, hermes) found on PATH; run: teamx install --agent <agent> --url $TEAMX_URL"

case ":$PATH:" in
  *":$bindir:"*) ;;
  *) say "note: $bindir is not on PATH; add it to your shell profile" ;;
esac
