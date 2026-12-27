#!/usr/bin/env bash
# A full round trip with the real program on the disk under $1:
#   smoke.sh <empty folder on the disk to test> <program> [disk|mount|none]
# The last argument is the kind of compression this disk must have.
set -euo pipefail
root=$1 cz=$2 kind=${3:-disk}
export CACHEZIP_HOME=$root
native() { if command -v cygpath >/dev/null; then cygpath -m "$1"; else echo "$1"; fi; }
if command -v cygpath >/dev/null; then CACHEZIP_HOME=$(cygpath -w "$root"); fi
cache=$root/code/app/target
src=${SMOKE_SRC:-$(go env GOROOT)/src}
mkdir -p "$cache/debug"
echo '[package]' >"$root/code/app/Cargo.toml"
printf 'Signature: 8a477f597d28d172789f06886806bc55' >"$cache/CACHEDIR.TAG"
cp -r "$src/net" "$src/runtime" "$cache/debug/"
chmod -R u+w "$cache"
find "$root/code" -exec touch -t 202601020304.05 {} +
sums() { (cd "$cache" && find . -type f -print0 | sort -z | xargs -0 cksum); }
before=$(sums)
same() { [ "$(sums)" = "$before" ] || { echo "FAIL: files differ after $1"; exit 1; }; echo "ok: files identical after $1"; }

"$cz" version
"$cz" disk
"$cz" list
p=$(native "$cache")
if [ "$kind" != none ]; then
  "$cz" compress "$p" --json | tee "$root/out.json"
  if [ "$kind" != btrfs ]; then # Btrfs does not report compressed sizes
    python3 -c 'import json, sys; r = json.load(open(sys.argv[1])); assert r["after_bytes"] < 0.8 * r["before_bytes"], r' "$(native "$root/out.json")"
  fi
  same compress
  "$cz" compressed
  if [ "$kind" != btrfs ]; then "$cz" restore "$p" && same decompress; fi
fi
"$cz" archive "$p"
[ ! -e "$cache" ] || { echo "FAIL: the folder is still there"; exit 1; }
"$cz" restore "$p"
same "archive and restore"
"$cz" free
"$cz" free --yes
"$cz" list
echo "smoke test passed ($kind)"
