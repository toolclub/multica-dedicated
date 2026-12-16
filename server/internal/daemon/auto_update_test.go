package daemon

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
)

// newAutoUpdateTestDaemon returns a Daemon stripped to just the pieces
// tryAutoUpdate touches, plus a sentinel cancelFunc the test can assert on to
// detect that triggerRestart fired. The caller is expected to install its own
// runUpdateFn before calling tryAutoUpdate when it wants to exercise the
// upgrade-success path.
func newAutoUpdateTestDaemon(t *testing.T, currentVersion string) (*Daemon, *atomic.Int32) {
	t.Helper()
	var restartCalls atomic.Int32
	d := &Daemon{
		cfg:    Config{CLIVersion: currentVersion, AutoUpdateEnabled: true},
		logger: slog.Default(),
		cancelFunc: func() {
			restartCalls.Add(1)
		},
	}
	d.runUpdateFn = func(string) (string, error) {
		t.Fatalf("runUpdateFn called unexpectedly")
		return "", nil
	}
	return d, &restartCalls
}

func withStubRelease(t *testing.T, release *cli.GitHubRelease, err error) {
	t.Helper()
	prev := fetchLatestRelease
	fetchLatestRelease = func() (*cli.GitHubRelease, error) { return release, err }
	t.Cleanup(func() { fetchLatestRelease = prev })
}

func TestTryAutoUpdate_SkipsWhenUpdating(t *testing.T) {
	d, restartCalls := newAutoUpdateTestDaemon(t, "v0.1.13")
	d.updating.Store(true)
	withStubRelease(t, &cli.GitHubRelease{TagName: "v0.1.14"}, nil)

	d.tryAutoUpdate(context.Background())

	if restartCalls.Load() != 0 {
		t.Fatalf("triggerRestart called while another update was in progress")
	}
}

func TestTryAutoUpdate_SkipsWhenTasksRunning(t *testing.T) {
	d, restartCalls := newAutoUpdateTestDaemon(t, "v0.1.13")
	d.activeTasks.Store(1)
	withStubRelease(t, &cli.GitHubRelease{TagName: "v0.1.14"}, nil)

	d.tryAutoUpdate(context.Background())

	if restartCalls.Load() != 0 {
		t.Fatalf("triggerRestart fired with active tasks; auto-update must defer")
	}
	if d.updating.Load() {
		t.Fatalf("updating flag should not have been claimed while tasks were running")
	}
}

// TestTryAutoUpdate_DefersWhenClaimInFlightAtBarrier covers the race the
// review flagged: cheap pre-fetch idle check passes (activeTasks == 0), then
// during the release fetch a poller decides to claim and bumps
// claimsInFlight. trySetClaimBarrier must observe that and defer rather than
// proceed into runUpdate (which would lead to a triggerRestart cancelling
// the just-claimed task mid-run).
func TestTryAutoUpdate_DefersWhenClaimInFlightAtBarrier(t *testing.T) {
	d, restartCalls := newAutoUpdateTestDaemon(t, "v0.1.13")
	withStubRelease(t, &cli.GitHubRelease{TagName: "v0.1.14"}, nil)

	d.claimsInFlight = 1 // poller is mid-ClaimTask while activeTasks is still 0

	d.tryAutoUpdate(context.Background())

	if restartCalls.Load() != 0 {
		t.Fatalf("triggerRestart fired despite a claim being in flight at the barrier")
	}
	if d.updating.Load() {
		t.Fatalf("updating flag must be released after a deferred upgrade so the next tick can retry")
	}
	if d.pauseClaims {
		t.Fatalf("pauseClaims must be cleared after a deferred upgrade")
	}
}

// TestTryAutoUpdate_HoldsBarrierAcrossRestart asserts the success path leaves
// pauseClaims set: process exit is imminent and clearing the barrier would
// open a window for a poller to claim a task that the imminent restart is
// about to cancel.
func TestTryAutoUpdate_HoldsBarrierAcrossRestart(t *testing.T) {
	d, restartCalls := newAutoUpdateTestDaemon(t, "v0.1.13")
	withStubRelease(t, &cli.GitHubRelease{TagName: "v0.1.14"}, nil)
	d.runUpdateFn = func(string) (string, error) { return "upgraded", nil }

	d.tryAutoUpdate(context.Background())

	if restartCalls.Load() != 1 {
		t.Fatalf("triggerRestart fired %d times, want 1", restartCalls.Load())
	}
	if !d.pauseClaims {
		t.Fatalf("pauseClaims must remain set across the restart kick; got cleared")
	}
}

// TestTryAutoUpdate_ReleasesBarrierOnUpgradeFailure asserts the failure path
// clears pauseClaims so the daemon can keep claiming tasks normally and
// retry the upgrade on the next tick.
func TestTryAutoUpdate_ReleasesBarrierOnUpgradeFailure(t *testing.T) {
	d, restartCalls := newAutoUpdateTestDaemon(t, "v0.1.13")
	withStubRelease(t, &cli.GitHubRelease{TagName: "v0.1.14"}, nil)
	d.runUpdateFn = func(string) (string, error) {
		return "brew network error", errors.New("brew upgrade failed")
	}

	d.tryAutoUpdate(context.Background())

	if restartCalls.Load() != 0 {
		t.Fatalf("triggerRestart fired despite upgrade failure")
	}
	if d.pauseClaims {
		t.Fatalf("pauseClaims must be cleared after a failed upgrade so pollers resume claiming")
	}
}

// TestTryEnterClaim_RespectsBarrier asserts the poller-side helper returns
// false while pauseClaims is held and that pairs of enter/exit balance the
// counter so a later barrier set sees idle.
func TestTryEnterClaim_RespectsBarrier(t *testing.T) {
	d := &Daemon{}

	if !d.tryEnterClaim() {
		t.Fatal("tryEnterClaim should succeed when barrier is unset")
	}
	d.exitClaim()
	if d.claimsInFlight != 0 {
		t.Fatalf("claimsInFlight not balanced: %d", d.claimsInFlight)
	}

	if !d.trySetClaimBarrier() {
		t.Fatal("trySetClaimBarrier should succeed when idle")
	}
	if d.tryEnterClaim() {
		t.Fatal("tryEnterClaim must refuse while barrier is held")
	}
	d.releaseClaimBarrier()
	if !d.tryEnterClaim() {
		t.Fatal("tryEnterClaim should succeed after barrier release")
	}
	d.exitClaim()
}

func TestTryAutoUpdate_SkipsWhenFetchFails(t *testing.T) {
	d, restartCalls := newAutoUpdateTestDaemon(t, "v0.1.13")
	withStubRelease(t, nil, errors.New("network down"))

	d.tryAutoUpdate(context.Background())

	if restartCalls.Load() != 0 {
		t.Fatalf("triggerRestart fired despite fetch failure")
	}
}

func TestTryAutoUpdate_SkipsWhenNotNewer(t *testing.T) {
	d, restartCalls := newAutoUpdateTestDaemon(t, "v0.1.13")
	withStubRelease(t, &cli.GitHubRelease{TagName: "v0.1.13"}, nil)

	d.tryAutoUpdate(context.Background())

	if restartCalls.Load() != 0 {
		t.Fatalf("triggerRestart fired even though latest == current")
	}
}

func TestTryAutoUpdate_RunsUpgradeAndRestartsOnNewer(t *testing.T) {
	d, restartCalls := newAutoUpdateTestDaemon(t, "v0.1.13")
	withStubRelease(t, &cli.GitHubRelease{TagName: "v0.1.14"}, nil)

	var upgradedTo string
	d.runUpdateFn = func(target string) (string, error) {
		upgradedTo = target
		return "upgraded", nil
	}

	d.tryAutoUpdate(context.Background())

	if upgradedTo != "v0.1.14" {
		t.Fatalf("runUpdateFn called with %q, want v0.1.14", upgradedTo)
	}
	if restartCalls.Load() != 1 {
		t.Fatalf("triggerRestart fired %d times, want 1", restartCalls.Load())
	}
	if !d.updating.Load() {
		t.Fatalf("updating flag should remain set across the restart kick; got cleared")
	}
}

// withStubLDAPVersion replaces the mirror probe and records the base URL it was
// asked for, so a test can assert both the channel and the origin it used.
func withStubLDAPVersion(t *testing.T, version string, err error, seenBaseURL *string) {
	t.Helper()
	prev := fetchLatestLDAPVersion
	fetchLatestLDAPVersion = func(serverBaseURL string) (string, error) {
		if seenBaseURL != nil {
			*seenBaseURL = serverBaseURL
		}
		return version, err
	}
	t.Cleanup(func() { fetchLatestLDAPVersion = prev })
}

// A Seiyon LDAP build pulls from the deployment's own CLI site: the server
// rejects any daemon that lacks the LDAP capability with HTTP 426, so the
// upstream GitHub channel is not a valid fallback for it.
func TestTryAutoUpdate_LDAPBuildPullsFromTheDeploymentSite(t *testing.T) {
	d, _ := newAutoUpdateTestDaemon(t, "0.4.44-ldap.20260921.1")
	d.cfg.ServerBaseURL = "https://multica.example.com"

	var seenBaseURL string
	withStubLDAPVersion(t, "0.4.44-ldap.20260921.2", nil, &seenBaseURL)
	// Reaching the upstream probe here would mean the wrong channel was chosen.
	withStubRelease(t, nil, errors.New("upstream GitHub must not be consulted for an LDAP build"))

	var upgradedTo string
	d.runUpdateFn = func(target string) (string, error) {
		upgradedTo = target
		return "upgraded", nil
	}

	d.tryAutoUpdate(context.Background())

	if upgradedTo != "0.4.44-ldap.20260921.2" {
		t.Fatalf("runUpdateFn called with %q, want the published LDAP version", upgradedTo)
	}
	if seenBaseURL != "https://multica.example.com" {
		t.Fatalf("mirror probe used base URL %q, want the configured server base URL", seenBaseURL)
	}
}

// The pull channel follows the running build, not configuration: an upstream
// build keeps updating from GitHub even when a server base URL is configured.
func TestTryAutoUpdate_UpstreamBuildKeepsGitHubChannel(t *testing.T) {
	d, _ := newAutoUpdateTestDaemon(t, "v0.1.13")
	d.cfg.ServerBaseURL = "https://multica.example.com"

	withStubLDAPVersion(t, "0.4.44-ldap.20260921.2", nil, nil)
	withStubRelease(t, &cli.GitHubRelease{TagName: "v0.1.14"}, nil)

	var upgradedTo string
	d.runUpdateFn = func(target string) (string, error) {
		upgradedTo = target
		return "upgraded", nil
	}

	d.tryAutoUpdate(context.Background())

	if upgradedTo != "v0.1.14" {
		t.Fatalf("runUpdateFn called with %q, want the upstream tag", upgradedTo)
	}
}

// A mirror that has nothing newer (or is unreachable) must leave the daemon
// alone rather than falling through to the upstream channel.
func TestTryAutoUpdate_LDAPBuildStaysPutWhenMirrorHasNothingNewer(t *testing.T) {
	d, restartCalls := newAutoUpdateTestDaemon(t, "0.4.44-ldap.20260921.1")
	d.cfg.ServerBaseURL = "https://multica.example.com"

	withStubLDAPVersion(t, "0.4.44-ldap.20260921.1", nil, nil)
	withStubRelease(t, &cli.GitHubRelease{TagName: "v9.9.9"}, nil)

	d.tryAutoUpdate(context.Background())

	if restartCalls.Load() != 0 {
		t.Fatalf("LDAP build restarted on a non-newer mirror version")
	}
}

// A server-triggered update that names an upstream version must be refused on
// an LDAP build rather than quietly installed: the machine would lose the
// capability the server requires and every later claim would answer 426.
func TestRunUpdate_LDAPBuildRefusesUpstreamTargets(t *testing.T) {
	prev := updateViaLDAPMirror
	updateViaLDAPMirror = func(string, string) (string, error) {
		t.Fatalf("LDAP mirror path must not run for an upstream target")
		return "", nil
	}
	t.Cleanup(func() { updateViaLDAPMirror = prev })

	d := &Daemon{
		cfg:    Config{CLIVersion: "0.4.44-ldap.20260921.2", ServerBaseURL: "https://multica.example.com"},
		logger: slog.Default(),
	}

	_, err := d.runUpdate("0.4.44")
	if err == nil {
		t.Fatalf("upstream target accepted on an LDAP build")
	}
	if !strings.Contains(err.Error(), "refusing to install") || !strings.Contains(err.Error(), cli.LDAPExecutionCapability) {
		t.Fatalf("error %q does not explain the refusal and the required capability", err)
	}
}

// An LDAP target is installed from the deployment's own CLI site, keyed off the
// server base URL the daemon already talks to.
func TestRunUpdate_LDAPBuildUsesTheDeploymentSite(t *testing.T) {
	type call struct{ baseURL, target string }
	var got call
	prev := updateViaLDAPMirror
	updateViaLDAPMirror = func(baseURL, target string) (string, error) {
		got = call{baseURL: baseURL, target: target}
		return "installed", nil
	}
	t.Cleanup(func() { updateViaLDAPMirror = prev })

	d := &Daemon{
		cfg:    Config{CLIVersion: "0.4.44-ldap.20260921.1", ServerBaseURL: "https://multica.example.com"},
		logger: slog.Default(),
	}

	out, err := d.runUpdate("0.4.44-ldap.20260921.2")
	if err != nil {
		t.Fatalf("runUpdate returned error: %v", err)
	}
	if out != "installed" {
		t.Fatalf("output = %q", out)
	}
	if got.baseURL != "https://multica.example.com" || got.target != "0.4.44-ldap.20260921.2" {
		t.Fatalf("mirror called with base %q target %q", got.baseURL, got.target)
	}
}

func TestTryAutoUpdate_DoesNotRestartOnUpgradeFailure(t *testing.T) {
	d, restartCalls := newAutoUpdateTestDaemon(t, "v0.1.13")
	withStubRelease(t, &cli.GitHubRelease{TagName: "v0.1.14"}, nil)

	d.runUpdateFn = func(string) (string, error) {
		return "brew: network error", errors.New("brew upgrade failed")
	}

	d.tryAutoUpdate(context.Background())

	if restartCalls.Load() != 0 {
		t.Fatalf("triggerRestart fired despite upgrade failure")
	}
	if d.updating.Load() {
		t.Fatalf("updating flag must be released after a failed upgrade so the next tick can retry")
	}
}

func TestAutoUpdateLoop_EarlyExits(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{
			name: "disabled by config",
			cfg:  Config{AutoUpdateEnabled: false, CLIVersion: "v0.1.13"},
		},
		{
			name: "managed by desktop",
			cfg:  Config{AutoUpdateEnabled: true, CLIVersion: "v0.1.13", LaunchedBy: "desktop"},
		},
		{
			name: "dev build",
			cfg:  Config{AutoUpdateEnabled: true, CLIVersion: "v0.1.13-235-gabcdef0"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &Daemon{cfg: tt.cfg, logger: slog.Default()}
			d.runUpdateFn = func(string) (string, error) {
				t.Fatalf("runUpdateFn called from an early-exit code path")
				return "", nil
			}
			withStubRelease(t, &cli.GitHubRelease{TagName: "v0.1.14"}, nil)

			done := make(chan struct{})
			go func() {
				d.autoUpdateLoop(context.Background())
				close(done)
			}()
			<-done
		})
	}
}
