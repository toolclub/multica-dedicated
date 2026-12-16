package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/daemon"
)

var updateDownloadTimeout time.Duration = cli.DefaultUpdateDownloadTimeout

var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Update multica to the latest version",
	RunE:  runUpdate,
}

func init() {
	updateCmd.Flags().DurationVar(&updateDownloadTimeout, "download-timeout", cli.DefaultUpdateDownloadTimeout, "Maximum time to wait for the release archive download")
}

func runUpdate(_ *cobra.Command, _ []string) error {
	if updateDownloadTimeout <= 0 {
		return fmt.Errorf("download timeout must be greater than zero")
	}

	fmt.Fprintf(os.Stderr, "Current version: %s (commit: %s, built: %s)\n", version, commit, date)

	// A Seiyon LDAP build must update from the deployment's own CLI site. The
	// upstream channel is not interchangeable for it: the server rejects a
	// daemon without the LDAP capability with HTTP 426, so installing a GitHub
	// release here would strand the machine.
	if cli.IsLDAPVersion(version) {
		return runLDAPUpdate()
	}

	// Check latest version from GitHub.
	// Check the configured release source.
	latest, err := cli.FetchLatestRelease()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not check latest version: %v\n", err)
	} else {
		latestVer := strings.TrimPrefix(latest.TagName, "v")
		currentVer := strings.TrimPrefix(version, "v")
		if currentVer == latestVer {
			fmt.Fprintln(os.Stderr, "Already up to date.")
			return nil
		}
		fmt.Fprintf(os.Stderr, "Latest version:  %s\n\n", latest.TagName)
	}

	// Detect installation method and update accordingly.
	if cli.IsBrewInstall() {
		fmt.Fprintln(os.Stderr, "Updating via Homebrew...")
		output, err := cli.UpdateViaBrew()
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", output)
			return fmt.Errorf("brew upgrade failed: %w\nYou can try manually: brew upgrade multica-ai/tap/multica", err)
		}
		fmt.Fprintln(os.Stderr, "Update complete.")
		return nil
	}

	// Not installed via brew — download the binary from the configured release source.
	if latest == nil {
		return fmt.Errorf("could not determine latest version; check the configured release source")
	}
	targetVersion := latest.TagName
	fmt.Fprintf(os.Stderr, "Downloading %s from the configured release source...\n", targetVersion)
	output, err := cli.UpdateViaDownloadWithTimeout(targetVersion, updateDownloadTimeout)
	if err != nil {
		return fmt.Errorf("update failed: %w", err)
	}
	fmt.Fprintf(os.Stderr, "%s\nUpdate complete.\n", output)
	return nil
}

// runLDAPUpdate resolves the deployment the CLI is configured for and installs
// the newest build that site publishes. Unlike the upstream path, the target is
// verified before installation (checksum plus the LDAP capability marker), so a
// mistake here cannot strip the capability the server requires.
func runLDAPUpdate() error {
	base := updateServerBaseURL()
	if base == "" {
		return fmt.Errorf("cannot determine the deployment CLI site; set MULTICA_SERVER_URL to your Multica server")
	}

	latest, err := cli.FetchLatestLDAPVersion(base)
	if err != nil {
		return fmt.Errorf("could not check the deployment CLI site at %s: %w", cli.LDAPMirrorBaseURL(base), err)
	}
	if !cli.IsNewerVersion(latest, version) {
		fmt.Fprintln(os.Stderr, "Already up to date.")
		return nil
	}

	fmt.Fprintf(os.Stderr, "Latest version:  %s\n", latest)
	fmt.Fprintf(os.Stderr, "Downloading %s from the deployment CLI site...\n", latest)
	output, err := cli.UpdateViaLDAPMirrorWithTimeout(base, latest, updateDownloadTimeout)
	if err != nil {
		return fmt.Errorf("update failed: %w", err)
	}
	fmt.Fprintf(os.Stderr, "%s\nUpdate complete.\n", output)
	return nil
}

// updateServerBaseURL resolves the server the daemon would talk to, so the
// manual command installs from the same deployment the machine reports to. The
// persisted daemon config is authoritative; MULTICA_SERVER_URL and the built-in
// default are the fallbacks, mirroring how the daemon itself resolves it.
func updateServerBaseURL() string {
	if cfg, err := daemon.LoadConfig(daemon.Overrides{AllowNoAgents: true, CLIVersion: version}); err == nil && cfg.ServerBaseURL != "" {
		return cfg.ServerBaseURL
	}
	raw := os.Getenv("MULTICA_SERVER_URL")
	if raw == "" {
		raw = daemon.DefaultServerURL
	}
	base, err := daemon.NormalizeServerBaseURL(raw)
	if err != nil {
		return ""
	}
	return base
}
