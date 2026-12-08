#!/bin/sh
# Builds the release files: trod for every supported computer, the recipes
# and trod.sh. They are what a GitHub release holds, and a folder of them on
# a USB key installs trod anywhere.
# Usage: sh build-release.sh FOLDER
set -e
out=${1:?usage: sh build-release.sh FOLDER}
mkdir -p "$out"
out=$(cd "$out" && pwd)
cd "$(dirname "$0")"
for platform in linux-amd64 linux-arm64 darwin-arm64; do
  CGO_ENABLED=0 GOOS=${platform%-*} GOARCH=${platform#*-} go build -trimpath -o "$out/trod-$platform" .
done
tar czf "$out/recipes.tar.gz" -C recipes .
cp trod.sh "$out/trod.sh"
echo "Ready in $out. On each computer, run: sh $out/trod.sh"
