#!/usr/bin/env bash
# Assemble already-built, clean-source CLIs into a static same-origin site.
set -euo pipefail
release_version="${1:-}"
output_dir="${2:-}"
if [[ ! "$release_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+-ldap\.[0-9]{8}\.[1-9][0-9]*$ || -z "$output_dir" ]]; then
  echo 'Usage: bash scripts/package-ldap-cli.sh <version-ldap.YYYYMMDD.N> <new-output-directory>' >&2
  exit 1
fi
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if [[ -e "$output_dir" ]]; then
  echo "Output exists; use a new staging directory: $output_dir" >&2
  exit 1
fi
source_commit="$(git -C "$repo_root" rev-parse HEAD)"
if [[ -n "$(git -C "$repo_root" status --porcelain)" ]]; then
  echo 'Release packaging requires a clean committed checkout.' >&2
  exit 1
fi
verify_sum() {
  if command -v sha256sum >/dev/null; then sha256sum -c SHA256SUMS; else shasum -a 256 -c SHA256SUMS; fi
}
for target_os in linux darwin windows; do
  for target_arch in amd64 arm64; do
    artifact_dir="$repo_root/server/bin/ldap/$release_version/$target_os-$target_arch"
    binary=multica
    [[ "$target_os" != windows ]] || binary=multica.exe
    for entry in "release_version=$release_version" "source_commit=$source_commit" 'source_state=clean' \
      "target=$target_os/$target_arch" 'capability=ldap-execution-lease-v1'; do
      grep -Fxq "$entry" "$artifact_dir/build-info.txt" || { echo "Invalid metadata: $artifact_dir ($entry)" >&2; exit 1; }
    done
    [[ -s "$artifact_dir/$binary" ]] || { echo "Missing binary: $artifact_dir/$binary" >&2; exit 1; }
    (cd "$artifact_dir" && verify_sum)
  done
done
# Validate every target before creating publishable output. latest.txt is
# written last, so a failed copy cannot look like an installable release.
mkdir -p "$output_dir/$release_version"
chmod 0755 "$output_dir" "$output_dir/$release_version"
for target_os in linux darwin windows; do
  for target_arch in amd64 arm64; do
    target="$target_os-$target_arch"
    mkdir -p "$output_dir/$release_version/$target"
    chmod 0755 "$output_dir/$release_version/$target"
    binary=multica
    [[ "$target_os" != windows ]] || binary=multica.exe
    for file in "$binary" SHA256SUMS build-info.txt; do
      cp "$repo_root/server/bin/ldap/$release_version/$target/$file" "$output_dir/$release_version/$target/$file"
      chmod 0644 "$output_dir/$release_version/$target/$file"
    done
  done
done
cp "$repo_root/deploy/ldap/cli/install.sh" "$output_dir/install.sh"
cp "$repo_root/deploy/ldap/cli/install.ps1" "$output_dir/install.ps1"
chmod 0644 "$output_dir/install.sh" "$output_dir/install.ps1"
printf '%s\n' "$release_version" > "$output_dir/latest.txt"
chmod 0644 "$output_dir/latest.txt"
printf 'Ready for upload: %s (release %s, source %s)\n' "$output_dir" "$release_version" "$source_commit"
