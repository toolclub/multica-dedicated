#!/usr/bin/env bash
# Build a standalone CLI from this LDAP distribution, never the public release.
set -euo pipefail

release_version="${1:-}"
target_os="${2:-}"
target_arch="${3:-}"
if [[ ! "$release_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+-ldap\.[0-9]{8}\.[1-9][0-9]*$ ]]; then
  echo 'Usage: bash scripts/build-ldap-cli.sh <version-ldap.YYYYMMDD.N> [linux|darwin|windows] [amd64|arm64]' >&2
  exit 1
fi

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
command -v go >/dev/null || { echo 'Go from server/go.mod is required.' >&2; exit 1; }
target_os="${target_os:-$(go env GOOS)}"
target_arch="${target_arch:-$(go env GOARCH)}"
case "$target_os/$target_arch" in
  linux/amd64|linux/arm64|darwin/amd64|darwin/arm64|windows/amd64|windows/arm64) ;;
  *) echo "Unsupported target: $target_os/$target_arch" >&2; exit 1 ;;
esac

source_commit="$(git -C "$repo_root" rev-parse HEAD)"
source_state=clean
if [[ -n "$(git -C "$repo_root" status --porcelain)" ]]; then
  source_state=dirty
  echo 'Warning: working tree has changes; this artifact is for verification, not release.' >&2
fi
build_time="${MULTICA_BUILD_TIME:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
if [[ ! "$build_time" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]]; then
  echo 'MULTICA_BUILD_TIME must be a UTC YYYY-MM-DDTHH:MM:SSZ timestamp.' >&2
  exit 1
fi
artifact_dir="$repo_root/server/bin/ldap/$release_version/$target_os-$target_arch"
if [[ -e "$artifact_dir" ]]; then
  echo "Output already exists; choose a new release batch: $artifact_dir" >&2
  exit 1
fi
mkdir -p "$artifact_dir"
binary=multica
[[ "$target_os" != windows ]] || binary=multica.exe
(
  cd "$repo_root/server"
  CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" go build -trimpath \
    -ldflags "-s -w -X main.version=$release_version -X main.commit=$source_commit -X main.date=$build_time" \
    -o "$artifact_dir/$binary" ./cmd/multica
)
(
  cd "$artifact_dir"
  if command -v sha256sum >/dev/null; then
    sha256sum "$binary" > SHA256SUMS
  else
    shasum -a 256 "$binary" > SHA256SUMS
  fi
  printf 'release_version=%s\nsource_commit=%s\nsource_state=%s\nbuilt_at=%s\ntarget=%s/%s\ncapability=ldap-execution-lease-v1\n' \
    "$release_version" "$source_commit" "$source_state" "$build_time" "$target_os" "$target_arch" > build-info.txt
)
printf 'Built: %s/%s\n' "$artifact_dir" "$binary"
