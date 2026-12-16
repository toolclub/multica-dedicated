#!/usr/bin/env bash
# Release assembly tests use inert files and a temporary Git repository.
set -euo pipefail
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fixture="$(mktemp -d)"
trap 'rm -rf -- "$fixture"' EXIT
mkdir -p "$fixture/repo/scripts" "$fixture/repo/deploy/ldap/cli"
cp "$repo_root/scripts/package-ldap-cli.sh" "$fixture/repo/scripts/"
cp "$repo_root/deploy/ldap/cli/install.sh" "$repo_root/deploy/ldap/cli/install.ps1" "$fixture/repo/deploy/ldap/cli/"
cd "$fixture/repo"
printf 'server/bin/\n' > .gitignore
git init -q
git add .
git -c user.name=Test -c user.email=test@example.invalid commit -qm fixture
source_commit="$(git rev-parse HEAD)"
version=0.4.37-ldap.20260910.99
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    dir="server/bin/ldap/$version/$os-$arch"
    mkdir -p "$dir"
    binary=multica
    [[ "$os" != windows ]] || binary=multica.exe
    printf 'inert %s %s\n' "$os" "$arch" > "$dir/$binary"
    (cd "$dir"; sha256sum "$binary" > SHA256SUMS)
    printf 'release_version=%s\nsource_commit=%s\nsource_state=clean\ntarget=%s/%s\ncapability=ldap-execution-lease-v1\n' \
      "$version" "$source_commit" "$os" "$arch" > "$dir/build-info.txt"
  done
done
reject() {
  if bash scripts/package-ldap-cli.sh "$version" "$fixture/site" >/dev/null 2>&1; then
    echo "Unexpected successful packaging: $1" >&2; exit 1
  fi
  [[ ! -e "$fixture/site/latest.txt" ]] || { echo 'Published pointer on failure' >&2; exit 1; }
}
printf dirty > untracked
reject dirty-checkout
rm untracked
target="server/bin/ldap/$version/linux-amd64"
cp "$target/build-info.txt" "$fixture/info"
printf 'source_state=dirty\n' > "$target/build-info.txt"
reject dirty-build
cp "$fixture/info" "$target/build-info.txt"
cp "$target/multica" "$fixture/binary"
printf tampered >> "$target/multica"
reject checksum-mismatch
cp "$fixture/binary" "$target/multica"
mv "$target/multica" "$fixture/missing"
reject missing-target
mv "$fixture/missing" "$target/multica"
bash scripts/package-ldap-cli.sh "$version" "$fixture/site" >/dev/null
[[ "$(< "$fixture/site/latest.txt")" == "$version" ]]
[[ -f "$fixture/site/install.sh" && -f "$fixture/site/install.ps1" ]]
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    (cd "$fixture/site/$version/$os-$arch"; sha256sum -c SHA256SUMS >/dev/null)
  done
done
if bash scripts/package-ldap-cli.sh "$version" "$fixture/site" >/dev/null 2>&1; then
  echo 'Overwrote an existing release' >&2; exit 1
fi
echo 'LDAP CLI release packaging tests passed'
