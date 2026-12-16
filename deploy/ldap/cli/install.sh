#!/usr/bin/env bash
# Install only the administrator-published LDAP CLI distribution.
set -euo pipefail

fail() { printf '%s\n' "$*" >&2; exit 1; }
base_url=''
release_version=''
allow_http=false
while [[ $# -gt 0 ]]; do
  case "$1" in
    --base-url|--version)
      [[ $# -ge 2 && -n "$2" ]] || fail "Missing value for $1"
      if [[ "$1" == --base-url ]]; then base_url="$2"; else release_version="$2"; fi
      shift 2 ;;
    --allow-http) allow_http=true; shift ;;
    --help)
      printf '%s\n' 'Usage: bash install.sh --base-url https://<server>/cli-downloads [--version <version-ldap.YYYYMMDD.N>] [--allow-http]'
      exit 0 ;;
    *) fail "Unknown argument: $1" ;;
  esac
done
[[ -n "$base_url" ]] || fail '--base-url is required; use your LDAP deployment URL.'
base_url="${base_url%/}"
[[ "$base_url" =~ ^https?://[^/?#@[:space:]]+(/[^?#[:space:]]*)?$ ]] || fail 'Invalid base URL.'
case "$base_url" in
  https://*) download_protocol='=https' ;;
  http://*)
    [[ "$allow_http" == true ]] || fail 'HTTP requires --allow-http; use it only on a trusted internal network.'
    download_protocol='=http,https' ;;
esac
valid_version() { [[ "$1" =~ ^[0-9]+\.[0-9]+\.[0-9]+-ldap\.[0-9]{8}\.[1-9][0-9]*$ ]]; }
[[ -z "$release_version" ]] || valid_version "$release_version" || fail 'Invalid LDAP release version.'
command -v curl >/dev/null || fail 'curl is required.'
if command -v sha256sum >/dev/null; then
  checksum() { sha256sum "$1"; }
elif command -v shasum >/dev/null; then
  checksum() { shasum -a 256 "$1"; }
else
  fail 'sha256sum or shasum is required.'
fi
case "$(uname -s)" in Linux) target_os=linux ;; Darwin) target_os=darwin ;; *) fail 'Supported systems: Linux and macOS.' ;; esac
case "$(uname -m)" in x86_64|amd64) target_arch=amd64 ;; aarch64|arm64) target_arch=arm64 ;; *) fail 'Supported architectures: amd64 and arm64.' ;; esac
download_dir="$(mktemp -d)"
install_temp=''
cleanup() {
  rm -f "$download_dir/latest.txt" "$download_dir/SHA256SUMS" "$download_dir/build-info.txt" "$download_dir/multica"
  rmdir "$download_dir"
  [[ -z "$install_temp" ]] || rm -f "$install_temp"
}
trap cleanup EXIT
fetch() {
  curl --fail --silent --show-error --location --max-redirs 5 \
    --proto "$download_protocol" --proto-redir '=https' \
    --connect-timeout 15 --max-time 300 --output "$2" "$1"
}
if [[ -z "$release_version" ]]; then
  fetch "$base_url/latest.txt" "$download_dir/latest.txt"
  release_version="$(< "$download_dir/latest.txt")"
  valid_version "$release_version" || fail 'latest.txt does not contain an exact LDAP release version.'
fi
artifact_url="$base_url/$release_version/$target_os-$target_arch"
fetch "$artifact_url/SHA256SUMS" "$download_dir/SHA256SUMS"
fetch "$artifact_url/build-info.txt" "$download_dir/build-info.txt"
grep -Fxq "release_version=$release_version" "$download_dir/build-info.txt" || fail 'Build metadata version mismatch.'
grep -Fxq "target=$target_os/$target_arch" "$download_dir/build-info.txt" || fail 'Build metadata platform mismatch.'
grep -Fxq 'capability=ldap-execution-lease-v1' "$download_dir/build-info.txt" || fail 'Build does not advertise the LDAP execution protocol.'
grep -Fxq 'source_state=clean' "$download_dir/build-info.txt" || fail 'Refusing an uncommitted verification build.'
checksum_line="$(< "$download_dir/SHA256SUMS")"
[[ "$checksum_line" =~ ^([[:xdigit:]]{64})[[:space:]][\ *]multica$ ]] || fail 'Invalid SHA256SUMS: expected exactly one multica checksum.'
expected_checksum="${BASH_REMATCH[1]}"
fetch "$artifact_url/multica" "$download_dir/multica"
actual_checksum="$(checksum "$download_dir/multica")"
[[ "${actual_checksum%% *}" == "$expected_checksum" ]] || fail 'CLI checksum mismatch; nothing installed.'
chmod 755 "$download_dir/multica"
reported_version="$("$download_dir/multica" --version)"
[[ "$reported_version" == "multica $release_version (commit: "* ]] || fail 'CLI reports a different release version; nothing installed.'
install_dir="${HOME:?HOME must be set}/.local/bin"
mkdir -p "$install_dir"
[[ ! -d "$install_dir/multica" ]] || fail 'The install target is a directory.'
install_temp="$(mktemp "$install_dir/.multica-install.XXXXXX")"
cp "$download_dir/multica" "$install_temp"
chmod 755 "$install_temp"
mv -f "$install_temp" "$install_dir/multica"
install_temp=''
printf 'Installed LDAP CLI %s at %s/multica\n' "$release_version" "$install_dir"
printf '%s\n' 'Ensure ~/.local/bin comes before other Multica installations in PATH.' 'Existing daemons are unchanged. Finish active tasks before restarting with this CLI.'
