package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestIsLDAPVersion(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"0.4.44-ldap.20260921.2", true},
		{"v0.4.44-ldap.20260921.2", true},
		{"0.4.44", false},
		{"v0.4.44", false},
		{"0.4.44-rc.1", false},
		{"0.2.15-235-gdaf0e935", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := IsLDAPVersion(tt.in); got != tt.want {
			t.Fatalf("IsLDAPVersion(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestLDAPMirrorBaseURL(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"https://multica.example.com", "https://multica.example.com/cli-downloads"},
		{"https://multica.example.com/", "https://multica.example.com/cli-downloads"},
		{"https://multica.example.com///", "https://multica.example.com/cli-downloads"},
		{"  https://multica.example.com  ", "https://multica.example.com/cli-downloads"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := LDAPMirrorBaseURL(tt.in); got != tt.want {
			t.Fatalf("LDAPMirrorBaseURL(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestParseBuildInfo(t *testing.T) {
	fields, err := parseBuildInfo([]byte("# comment\nrelease_version=0.4.44-ldap.20260921.2\ncapability=ldap-execution-lease-v1\n\n"))
	if err != nil {
		t.Fatalf("parseBuildInfo returned error: %v", err)
	}
	if fields["release_version"] != "0.4.44-ldap.20260921.2" {
		t.Fatalf("release_version = %q", fields["release_version"])
	}
	if fields["capability"] != "ldap-execution-lease-v1" {
		t.Fatalf("capability = %q", fields["capability"])
	}

	if _, err := parseBuildInfo([]byte("not a key value pair\n")); err == nil {
		t.Fatalf("malformed line accepted")
	}
	if _, err := parseBuildInfo([]byte("\n# only comments\n")); err == nil {
		t.Fatalf("empty build info accepted")
	}
}

func TestVerifyLDAPBuildInfo(t *testing.T) {
	tests := []struct {
		name      string
		fields    map[string]string
		version   string
		wantError bool
	}{
		{
			name:    "capability present",
			fields:  map[string]string{"release_version": "0.4.44-ldap.20260921.2", "capability": "ldap-execution-lease-v1"},
			version: "0.4.44-ldap.20260921.2",
		},
		{
			name:    "capability among several",
			fields:  map[string]string{"capability": "skill-bundles-v1, ldap-execution-lease-v1"},
			version: "0.4.44-ldap.20260921.2",
		},
		{
			name:      "upstream build has no capability",
			fields:    map[string]string{"release_version": "0.4.44"},
			version:   "0.4.44-ldap.20260921.2",
			wantError: true,
		},
		{
			name:      "published version mismatch",
			fields:    map[string]string{"release_version": "0.4.44-ldap.20260921.1", "capability": "ldap-execution-lease-v1"},
			version:   "0.4.44-ldap.20260921.2",
			wantError: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := verifyLDAPBuildInfo(tt.fields, tt.version)
			if tt.wantError && err == nil {
				t.Fatalf("expected an error, got nil")
			}
			if !tt.wantError && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

// mirrorServer serves the layout scripts/package-ldap-cli.sh publishes. mutate,
// when set, rewrites the build info and checksum manifest before they are
// served so a test can exercise the fail-closed paths.
func mirrorServer(t *testing.T, version string, binary []byte, mutate func(buildInfo, manifest string) (string, string)) *httptest.Server {
	t.Helper()

	sum := sha256.Sum256(binary)
	manifest := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), ldapMirrorBinaryName(runtime.GOOS))
	buildInfo := fmt.Sprintf("release_version=%s\nsource_commit=deadbeef\nsource_state=clean\nbuilt_at=2026-09-21T00:06:22Z\ntarget=%s/%s\ncapability=%s\n",
		version, runtime.GOOS, runtime.GOARCH, LDAPExecutionCapability)
	if mutate != nil {
		buildInfo, manifest = mutate(buildInfo, manifest)
	}

	dir := fmt.Sprintf("/cli-downloads/%s/%s", version, ldapMirrorPlatformDir(runtime.GOOS, runtime.GOARCH))
	mux := http.NewServeMux()
	mux.HandleFunc(dir+"/"+ldapMirrorBuildInfoName, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, buildInfo)
	})
	mux.HandleFunc(dir+"/"+ldapMirrorManifestName, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, manifest)
	})
	mux.HandleFunc(dir+"/"+ldapMirrorBinaryName(runtime.GOOS), func(w http.ResponseWriter, _ *http.Request) {
		w.Write(binary)
	})
	mux.HandleFunc("/cli-downloads/"+ldapMirrorLatestName, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, version+"\n")
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

// installedBinary writes a stand-in for the running CLI and returns its path.
func installedBinary(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "multica")
	if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
		t.Fatalf("write stand-in binary: %v", err)
	}
	return path
}

func TestFetchLatestLDAPVersion(t *testing.T) {
	server := mirrorServer(t, "0.4.44-ldap.20260921.2", []byte("new"), nil)

	got, err := FetchLatestLDAPVersion(server.URL)
	if err != nil {
		t.Fatalf("FetchLatestLDAPVersion returned error: %v", err)
	}
	if got != "0.4.44-ldap.20260921.2" {
		t.Fatalf("version = %q", got)
	}

	if _, err := FetchLatestLDAPVersion(""); err == nil {
		t.Fatalf("empty server base URL accepted")
	}
	if _, err := FetchLatestLDAPVersion(server.URL + "/missing"); err == nil {
		t.Fatalf("unreachable site accepted")
	}
}

func TestInstallLDAPMirrorBinary_ReplacesTheBinary(t *testing.T) {
	const version = "0.4.44-ldap.20260921.2"
	server := mirrorServer(t, version, []byte("new binary"), nil)
	exePath := installedBinary(t, "old binary")

	out, err := installLDAPMirrorBinary(server.URL, version, exePath, 5*time.Second)
	if err != nil {
		t.Fatalf("install returned error: %v", err)
	}
	if !strings.Contains(out, version) {
		t.Fatalf("output %q does not mention the installed version", out)
	}

	contents, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatalf("read replaced binary: %v", err)
	}
	if string(contents) != "new binary" {
		t.Fatalf("binary contents = %q, want the published payload", contents)
	}
	info, err := os.Stat(exePath)
	if err != nil {
		t.Fatalf("stat replaced binary: %v", err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v, want the original 0755 preserved", info.Mode().Perm())
	}
}

func TestInstallLDAPMirrorBinary_FailsClosed(t *testing.T) {
	const version = "0.4.44-ldap.20260921.2"

	tests := []struct {
		name    string
		mutate  func(buildInfo, manifest string) (string, string)
		target  string
		wantErr string
	}{
		{
			name: "checksum mismatch",
			mutate: func(buildInfo, _ string) (string, string) {
				return buildInfo, strings.Repeat("0", 64) + "  " + ldapMirrorBinaryName(runtime.GOOS) + "\n"
			},
			target:  version,
			wantErr: "checksum mismatch",
		},
		{
			name: "published build lacks the LDAP capability",
			mutate: func(buildInfo, manifest string) (string, string) {
				return strings.Replace(buildInfo, "capability="+LDAPExecutionCapability, "capability=", 1), manifest
			},
			target:  version,
			wantErr: LDAPExecutionCapability,
		},
		{
			name: "published build advertises a different version",
			mutate: func(buildInfo, manifest string) (string, string) {
				return strings.Replace(buildInfo, "release_version="+version, "release_version=0.4.44-ldap.20260921.1", 1), manifest
			},
			target:  version,
			wantErr: "0.4.44-ldap.20260921.1",
		},
		{
			name:    "target is not an LDAP release",
			target:  "0.4.44",
			wantErr: "not an LDAP release version",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := mirrorServer(t, version, []byte("new binary"), tt.mutate)
			exePath := installedBinary(t, "old binary")

			_, err := installLDAPMirrorBinary(server.URL, tt.target, exePath, 5*time.Second)
			if err == nil {
				t.Fatalf("expected an error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error %q does not mention %q", err, tt.wantErr)
			}
			contents, readErr := os.ReadFile(exePath)
			if readErr != nil {
				t.Fatalf("read binary: %v", readErr)
			}
			if string(contents) != "old binary" {
				t.Fatalf("failed install still replaced the binary with %q", contents)
			}
		})
	}
}
