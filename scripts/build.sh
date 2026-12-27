#!/usr/bin/env bash
# Builds every release file into dist/: ./scripts/build.sh 0.1.0
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:?usage: build.sh <version>}
rm -rf dist && mkdir -p dist/npm
export CGO_ENABLED=0
main=dist/npm/cachezip
cp -r npm/cachezip "$main"
cp README.md LICENSE "$main/"
optional=""
for target in linux/amd64/x64 linux/arm64/arm64 darwin/amd64/x64 darwin/arm64/arm64 windows/amd64/x64 windows/arm64/arm64; do
  IFS=/ read -r os arch cpu <<<"$target"
  node_os=$os exe=cachezip
  if [ "$os" = windows ]; then node_os=win32 exe=cachezip.exe; fi
  pkg=cachezip-$node_os-$cpu dir=dist/npm/cachezip-$node_os-$cpu
  mkdir -p "$dir"
  GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X github.com/YashMahawa/cachezip/internal/engine.Version=$version" -o "$dir/$exe" .
  cp LICENSE "$dir/"
  printf '# %s\n\nThe %s %s program of [cachezip](https://www.npmjs.com/package/cachezip). Install that instead.\n' "$pkg" "$node_os" "$cpu" >"$dir/README.md"
  cat >"$dir/package.json" <<JSON
{
  "name": "$pkg",
  "version": "$version",
  "description": "The $node_os $cpu program of cachezip",
  "homepage": "https://github.com/YashMahawa/cachezip",
  "repository": { "type": "git", "url": "git+https://github.com/YashMahawa/cachezip.git" },
  "license": "MIT",
  "os": ["$node_os"],
  "cpu": ["$cpu"],
  "files": ["$exe"],
  "preferUnplugged": true
}
JSON
  optional+="${optional:+, }\"$pkg\": \"$version\""
  if [ "$os" = windows ]; then
    (cd "$dir" && python3 -c 'import sys, zipfile; z = zipfile.ZipFile(sys.argv[1], "w", zipfile.ZIP_DEFLATED); [z.write(f) for f in ("cachezip.exe", "LICENSE")]; z.close()' "../../cachezip-windows-$cpu.zip")
  else
    tar -C "$dir" -czf "dist/cachezip-$os-$cpu.tar.gz" cachezip LICENSE
  fi
done
sed -i.bak -e "s/\"version\": \"0.0.0\"/\"version\": \"$version\"/" -e "s/\"license\": \"MIT\",/\"license\": \"MIT\",\n  \"optionalDependencies\": { $optional },/" "$main/package.json"
rm "$main/package.json.bak"
(cd dist && { sha256sum cachezip-* 2>/dev/null || shasum -a 256 cachezip-*; } >checksums.txt)
cat dist/checksums.txt
