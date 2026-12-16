package cli

import (
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"time"
)

// The Seiyon LDAP distribution ships its own CLI site instead of consuming the
// upstream GitHub releases: the server rejects any daemon that does not
// advertise LDAPExecutionCapability (server/internal/handler/ldap.go), so
// installing an upstream build would strand the machine on HTTP 426. The layout
// below is produced by scripts/package-ldap-cli.sh and published under the
// deployment's own origin, which lets a client update itself without ever
// reaching GitHub:
//
//	{base}/cli-downloads/latest.txt
//	{base}/cli-downloads/{version}/{goos}-{goarch}/multica[.exe]
//	{base}/cli-downloads/{version}/{goos}-{goarch}/SHA256SUMS
//	{base}/cli-downloads/{version}/{goos}-{goarch}/build-info.txt
const (
	// LDAPExecutionCapability is the daemon capability the LDAP server requires
	// on every task claim. A build that lacks it is unusable in this
	// deployment, which is why the mirror path refuses to install one.
	LDAPExecutionCapability = "ldap-execution-lease-v1"

	ldapMirrorSiteDir       = "cli-downloads"
	ldapMirrorLatestName    = "latest.txt"
	ldapMirrorManifestName  = "SHA256SUMS"
	ldapMirrorBuildInfoName = "build-info.txt"
)

// IsLDAPVersion reports whether v is a Seiyon LDAP build
// ("X.Y.Z-ldap.YYYYMMDD.N") rather than an upstream release. It is the switch
// between the mirror update channel and the upstream GitHub one.
func IsLDAPVersion(v string) bool {
	parsed, ok := parseReleaseVersion(v)
	return ok && parsed.ldap
}

// LDAPMirrorBaseURL returns the public CLI site base URL for a deployment,
// derived from the same server base URL the daemon already talks to. Returns ""
// when the server base URL is empty, which callers treat as "no self-update
// channel available".
func LDAPMirrorBaseURL(serverBaseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(serverBaseURL), "/")
	if base == "" {
		return ""
	}
	return base + "/" + ldapMirrorSiteDir
}

// FetchLatestLDAPVersion reads the site's latest.txt, which holds just the
// version string published by scripts/package-ldap-cli.sh. A body that is not
// an LDAP version fails closed: without it the poller cannot tell "no release
// yet" apart from "someone pointed us at the wrong site".
func FetchLatestLDAPVersion(serverBaseURL string) (string, error) {
	base := LDAPMirrorBaseURL(serverBaseURL)
	if base == "" {
		return "", fmt.Errorf("no server base URL to resolve the deployment CLI site")
	}
	body, err := fetchURLBytes(base+"/"+ldapMirrorLatestName, DefaultUpdateDownloadTimeout)
	if err != nil {
		return "", fmt.Errorf("fetch %s: %w", ldapMirrorLatestName, err)
	}
	version := strings.TrimSpace(string(body))
	if !IsLDAPVersion(version) {
		return "", fmt.Errorf("%s does not hold an LDAP release version (got %q)", ldapMirrorLatestName, version)
	}
	return version, nil
}

// UpdateViaLDAPMirror downloads targetVersion for the running platform from the
// deployment CLI site and replaces the current executable in place.
func UpdateViaLDAPMirror(serverBaseURL, targetVersion string) (string, error) {
	return UpdateViaLDAPMirrorWithTimeout(serverBaseURL, targetVersion, DefaultUpdateDownloadTimeout)
}

// UpdateViaLDAPMirrorWithTimeout is UpdateViaLDAPMirror with a caller-selected
// timeout, used by tests.
func UpdateViaLDAPMirrorWithTimeout(serverBaseURL, targetVersion string, downloadTimeout time.Duration) (string, error) {
	exePath, err := resolveExecutablePath()
	if err != nil {
		return "", err
	}
	return installLDAPMirrorBinary(serverBaseURL, targetVersion, exePath, downloadTimeout)
}

// installLDAPMirrorBinary performs the download-and-replace against an explicit
// target path so tests can exercise the real install path without touching the
// test binary itself.
func installLDAPMirrorBinary(serverBaseURL, targetVersion, exePath string, downloadTimeout time.Duration) (string, error) {
	if !IsLDAPVersion(targetVersion) {
		return "", fmt.Errorf("%q is not an LDAP release version", targetVersion)
	}
	base := LDAPMirrorBaseURL(serverBaseURL)
	if base == "" {
		return "", fmt.Errorf("no server base URL to resolve the deployment CLI site")
	}
	timeout := updateDownloadTimeoutOrDefault(downloadTimeout)

	platformDir := ldapMirrorPlatformDir(runtime.GOOS, runtime.GOARCH)
	binaryName := ldapMirrorBinaryName(runtime.GOOS)
	releaseBase := base + "/" + url.PathEscape(targetVersion) + "/" + platformDir

	// Pull the provenance files before the binary: an incomplete publication
	// (binary uploaded, manifest or build info not yet) must fail before we eat
	// the payload, and both checks have to pass before anything is written to
	// disk. Failures here are not retried within this call — the next poll tick
	// retries, and a persistent failure surfaces in the daemon log.
	buildInfoData, err := fetchURLBytes(releaseBase+"/"+ldapMirrorBuildInfoName, timeout)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", ldapMirrorBuildInfoName, err)
	}
	buildInfo, err := parseBuildInfo(buildInfoData)
	if err != nil {
		return "", fmt.Errorf("parse %s: %w", ldapMirrorBuildInfoName, err)
	}
	if err := verifyLDAPBuildInfo(buildInfo, targetVersion); err != nil {
		return "", err
	}

	manifestData, err := fetchURLBytes(releaseBase+"/"+ldapMirrorManifestName, timeout)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", ldapMirrorManifestName, err)
	}
	expectedSum, err := parseChecksumManifest(manifestData, binaryName)
	if err != nil {
		return "", fmt.Errorf("parse %s: %w", ldapMirrorManifestName, err)
	}

	binaryData, err := fetchURLBytes(releaseBase+"/"+binaryName, timeout)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", binaryName, err)
	}
	if err := verifyAssetSHA256(binaryData, expectedSum, binaryName); err != nil {
		// Do not replace the running binary; the next tick retries.
		return "", fmt.Errorf("verify download: %w", err)
	}

	if err := replaceExecutable(exePath, binaryData); err != nil {
		return "", err
	}
	return fmt.Sprintf("Downloaded %s %s and replaced %s", targetVersion, platformDir, exePath), nil
}

// parseBuildInfo reads the packaging script's "key=value" provenance file.
// Unknown keys are kept rather than rejected so a future field cannot make an
// otherwise valid release uninstallable.
func parseBuildInfo(body []byte) (map[string]string, error) {
	fields := make(map[string]string)
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("malformed line %q", line)
		}
		fields[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("empty build info")
	}
	return fields, nil
}

// verifyLDAPBuildInfo fails closed unless the published build advertises the
// capability this deployment's server requires. The check is what makes it
// impossible to install an upstream artifact by accident: an upstream build has
// no build info at all, and an LDAP build always names the capability.
func verifyLDAPBuildInfo(fields map[string]string, targetVersion string) error {
	if published := fields["release_version"]; published != "" && published != targetVersion {
		return fmt.Errorf("published build info describes %s, not the requested %s", published, targetVersion)
	}
	for _, capability := range strings.FieldsFunc(fields["capability"], func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	}) {
		if capability == LDAPExecutionCapability {
			return nil
		}
	}
	return fmt.Errorf("published build does not advertise %s; refusing to install a build this server would reject with HTTP 426", LDAPExecutionCapability)
}

func ldapMirrorPlatformDir(goos, goarch string) string {
	return goos + "-" + goarch
}

func ldapMirrorBinaryName(goos string) string {
	if goos == "windows" {
		return "multica.exe"
	}
	return "multica"
}
