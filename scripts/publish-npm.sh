#!/usr/bin/env bash
# Publishes dist/npm: the programs first, then the package that needs them.
set -euo pipefail
cd "$(dirname "$0")/../dist/npm"
version=$(node -p 'require("./cachezip/package.json").version')
for p in cachezip-*/ cachezip/; do
  p=${p%/}
  if npm view "$p@$version" version >/dev/null 2>&1; then
    echo "$p@$version is already there"
  else
    npm publish "./$p" --access public "$@"
  fi
done
