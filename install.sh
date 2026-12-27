#!/bin/sh
# Installs cachezip for this account, without root:
#   curl -fsSL https://raw.githubusercontent.com/YashMahawa/cachezip/main/install.sh | sh
# CACHEZIP_BIN chooses the folder (default ~/.local/bin), CACHEZIP_VERSION a version.
set -eu
main() {
  case $(uname -s) in Linux) os=linux ;; Darwin) os=darwin ;; *) die "use npm install -g cachezip on this system" ;; esac
  case $(uname -m) in x86_64 | amd64) cpu=x64 ;; aarch64 | arm64) cpu=arm64 ;; *) die "no build for $(uname -m)" ;; esac
  # An Intel shell on Apple silicon should still get the native program.
  if [ "$os" = darwin ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null)" = 1 ]; then cpu=arm64; fi
  bin=${CACHEZIP_BIN:-$HOME/.local/bin}
  file=cachezip-$os-$cpu.tar.gz
  from=${CACHEZIP_FROM:-https://github.com/YashMahawa/cachezip/releases/latest/download}
  if [ -n "${CACHEZIP_VERSION:-}" ]; then from=https://github.com/YashMahawa/cachezip/releases/download/v${CACHEZIP_VERSION#v}; fi
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  get "$from/$file" "$tmp/$file"
  get "$from/checksums.txt" "$tmp/checksums.txt"
  want=$(awk -v f="$file" '$2 == f { print $1 }' "$tmp/checksums.txt")
  if command -v sha256sum >/dev/null; then have=$(sha256sum "$tmp/$file"); else have=$(shasum -a 256 "$tmp/$file"); fi
  if [ -z "$want" ] || [ "$want" != "${have%% *}" ]; then die "the download does not match its checksum; nothing was installed"; fi
  tar -xzf "$tmp/$file" -C "$tmp"
  mkdir -p "$bin"
  mv "$tmp/cachezip" "$bin/.cachezip.new"
  chmod 755 "$bin/.cachezip.new"
  mv "$bin/.cachezip.new" "$bin/cachezip"
  echo "Installed $("$bin/cachezip" version) in $bin"
  case :$PATH: in *:"$bin":*) echo "Start it with: cachezip" ;; *) echo "Add $bin to your PATH, or start it with: $bin/cachezip" ;; esac
}
get() {
  if command -v curl >/dev/null; then curl -fsSL "$1" -o "$2"; else wget -qO "$2" "$1"; fi || die "could not download $1"
}
die() {
  echo "cachezip: $1" >&2
  exit 1
}
main
