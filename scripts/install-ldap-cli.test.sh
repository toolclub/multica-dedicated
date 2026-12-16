#!/usr/bin/env bash
# Network-free installer checks with a fake release server and executable.
set -euo pipefail
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
test_dir="$(mktemp -d)"
trap 'rm -rf "$test_dir"' EXIT
mkdir -p "$test_dir/bin" "$test_dir/home"
export LDAP_INSTALL_TEST_DIR="$test_dir"
cat > "$test_dir/bin/uname" <<'EOF'
#!/usr/bin/env bash
case "$1" in -s) echo Linux ;; -m) echo x86_64 ;; esac
EOF
cat > "$test_dir/bin/curl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ "$*" == *'--fail'* && "$*" == *'--proto-redir =https'* ]] || exit 90
output=''
while [[ $# -gt 0 ]]; do
  case "$1" in --output) output="$2"; shift 2 ;; *) url="$1"; shift ;; esac
done
[[ "${LDAP_INSTALL_CASE:-}" != network ]] || exit 22
case "$url" in
  */latest.txt)
    if [[ "${LDAP_INSTALL_CASE:-}" == traversal ]]; then echo '../bad' > "$output"; else echo '0.4.41-ldap.20260910.1' > "$output"; fi ;;
  */build-info.txt)
    printf 'release_version=%s\ntarget=linux/amd64\ncapability=ldap-execution-lease-v1\nsource_state=%s\n' "${LDAP_INSTALL_METADATA_VERSION:-0.4.41-ldap.20260910.1}" "${LDAP_INSTALL_SOURCE_STATE:-clean}" > "$output" ;;
  */SHA256SUMS) cp "$LDAP_INSTALL_TEST_DIR/SHA256SUMS" "$output" ;;
  */multica) cp "$LDAP_INSTALL_TEST_DIR/payload" "$output" ;;
  *) exit 91 ;;
esac
EOF
cat > "$test_dir/payload" <<'EOF'
#!/usr/bin/env bash
touch "$LDAP_INSTALL_TEST_DIR/executed"
printf 'multica %s (commit: test, built: test)\n' "${LDAP_INSTALL_BINARY_VERSION:-0.4.41-ldap.20260910.1}"
EOF
chmod +x "$test_dir/bin/curl" "$test_dir/bin/uname"
checksum="$(sha256sum "$test_dir/payload")"
printf '%s  multica\n' "${checksum%% *}" > "$test_dir/SHA256SUMS"
run_installer() {
  HOME="$test_dir/home" PATH="$test_dir/bin:$PATH" bash "$repo_root/deploy/ldap/cli/install.sh" "$@" > "$test_dir/output" 2>&1
}
expect_failure() {
  if run_installer "$@"; then echo 'Expected installer failure' >&2; exit 1; fi
}
base_args=(--base-url https://example.internal/cli-downloads)
expect_failure
expect_failure "${base_args[@]}" --version ../bad
expect_failure --base-url http://example.internal/cli-downloads
LDAP_INSTALL_CASE=network expect_failure "${base_args[@]}"
LDAP_INSTALL_CASE=traversal expect_failure "${base_args[@]}"
LDAP_INSTALL_METADATA_VERSION=0.4.41-ldap.20260910.2 expect_failure "${base_args[@]}"
LDAP_INSTALL_SOURCE_STATE=dirty expect_failure "${base_args[@]}"
[[ ! -e "$test_dir/executed" ]] || exit 1
cp "$test_dir/SHA256SUMS" "$test_dir/good-checksum"
printf '%064d  multica\n' 0 > "$test_dir/SHA256SUMS"
expect_failure "${base_args[@]}"
[[ ! -e "$test_dir/executed" ]] || { echo 'Executed unverified payload' >&2; exit 1; }
cp "$test_dir/good-checksum" "$test_dir/SHA256SUMS"
LDAP_INSTALL_BINARY_VERSION=0.4.41 expect_failure "${base_args[@]}"
[[ ! -e "$test_dir/home/.local/bin/multica" ]] || exit 1
run_installer "${base_args[@]}"
[[ -x "$test_dir/home/.local/bin/multica" ]] || exit 1
cmp "$test_dir/payload" "$test_dir/home/.local/bin/multica"
printf '%064d  multica\n' 0 > "$test_dir/SHA256SUMS"
expect_failure "${base_args[@]}"
cmp "$test_dir/payload" "$test_dir/home/.local/bin/multica"
cp "$test_dir/good-checksum" "$test_dir/SHA256SUMS"
run_installer --base-url http://example.internal/cli-downloads --allow-http --version 0.4.41-ldap.20260910.1
printf '%s\n' 'LDAP CLI installer tests passed.'
