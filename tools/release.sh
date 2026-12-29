#!/usr/bin/env bash
# Builds a binary per system into dist/, then runs the one for this system with only git beside it.
#   tools/release.sh v0.2.0
set -euo pipefail
version=${1:?give a version like v0.2.0}
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "$version is not like v0.2.0" >&2; exit 2; }
cd "$(dirname "$0")/.."
mkdir -p dist
rm -f dist/sluice-* dist/SHA256SUMS

for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  system=${target%/*} chip=${target#*/}
  name="sluice-${system/darwin/macos}-$chip"
  [ "$system" = windows ] && name="$name.exe"
  CGO_ENABLED=0 GOOS=$system GOARCH=$chip \
    go build -trimpath -ldflags "-s -w -X main.version=$version" -o "dist/$name" .
done
(cd dist && { sha256sum sluice-* 2>/dev/null || shasum -a 256 sluice-*; } > SHA256SUMS)

system=$(go env GOOS) ending=$(go env GOEXE)
file="dist/sluice-${system/darwin/macos}-$(go env GOARCH)$ending"
room=$(mktemp -d)
mkdir "$room/only" "$room/new project"
cp "$file" "$room/only/sluice$ending"
if [ "$system" = windows ]; then
  PATH="$room/only:$(dirname "$(command -v git)")"
else
  ln -s "$(command -v git)" "$room/only/git"
  PATH="$room/only"
fi
export PATH
for tool in go python python3 node; do
  if command -v "$tool"; then echo "$tool is still in reach" >&2; exit 1; fi
done
[ "$(sluice version)" = "$version" ]
sluice demo
sluice prove
cd "$room/new project"
git init --quiet -b main
git config user.name try
git config user.email try@sluice.invalid
sluice init
git add --all
git commit --quiet -m start
sluice check skills
sluice lint-skills
sluice autonomy
sluice eval untested create-skill
key=$(sluice keygen)
[ "${#key}" = 64 ]
echo "built $version for six systems and ran $file with only git beside it"
