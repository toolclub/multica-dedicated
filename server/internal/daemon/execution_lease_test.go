package daemon

import (
	"context"
	"errors"
	"testing"
	"time"
)

// shrinkGrace keeps the grace window from dominating test runtimes.
func shrinkGrace(t *testing.T, d time.Duration) {
	t.Helper()
	previous := executionLeaseGrace
	executionLeaseGrace = d
	t.Cleanup(func() { executionLeaseGrace = previous })
}

// A transient renewal failure must not end a run at the server's lease
// deadline: the client keeps working through the grace window and only stops
// when that window passes without a successful renewal.
func TestExecutionLeaseLapsesOnlyAfterGrace(t *testing.T) {
	shrinkGrace(t, 60*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stopReason := make(chan leaseStopReason, 1)
	stop := watchExecutionLease(ctx, time.Now().Add(40*time.Millisecond), 10*time.Millisecond,
		func(context.Context) (time.Time, error) {
			return time.Time{}, errors.New("directory unavailable")
		},
		func(reason leaseStopReason) { stopReason <- reason },
	)

	select {
	case <-stop:
		t.Fatal("transient renewal failure stopped the run before the grace window")
	case <-time.After(70 * time.Millisecond):
	}

	select {
	case <-stop:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("a lapsed lease never stopped the run")
	}
	select {
	case reason := <-stopReason:
		if reason != leaseStopLapsed {
			t.Fatalf("stop reason = %q, want %q", reason, leaseStopLapsed)
		}
	default:
		t.Fatal("no stop reason reported")
	}
}

// A success inside the grace window extends it: steady renewals keep the run
// alive indefinitely.
func TestExecutionLeaseSurvivesGapsShorterThanGrace(t *testing.T) {
	shrinkGrace(t, 120*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	attempt := 0
	stop := watchExecutionLease(ctx, time.Now().Add(30*time.Millisecond), 10*time.Millisecond,
		func(context.Context) (time.Time, error) {
			attempt++
			// Two failures in a row (well past the soft deadline) followed by a
			// successful renewal: the run must survive.
			if attempt <= 2 {
				return time.Time{}, errors.New("network unreachable")
			}
			return time.Now().Add(30 * time.Millisecond), nil
		},
		nil,
	)

	select {
	case <-stop:
		t.Fatal("steady renewals after a gap stopped the run")
	case <-time.After(250 * time.Millisecond):
	}
}

// A refusal from the server is final: the task is finished or the employee was
// revoked, so the run stops at once instead of waiting out the grace.
func TestExecutionLeaseStopsImmediatelyOnServerRefusal(t *testing.T) {
	shrinkGrace(t, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stopReason := make(chan leaseStopReason, 1)
	stop := watchExecutionLease(ctx, time.Now().Add(time.Second), 5*time.Millisecond,
		func(context.Context) (time.Time, error) { return time.Time{}, &requestError{StatusCode: 403} },
		func(reason leaseStopReason) { stopReason <- reason },
	)

	select {
	case <-stop:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("server refusal did not stop the run")
	}
	select {
	case reason := <-stopReason:
		if reason != leaseStopRejected {
			t.Fatalf("stop reason = %q, want %q", reason, leaseStopRejected)
		}
	default:
		t.Fatal("no stop reason reported")
	}
}

func TestExecutionLeaseHealthyRenewalAndRevocation(t *testing.T) {
	shrinkGrace(t, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	count := 0
	stop := watchExecutionLease(ctx, time.Now().Add(60*time.Millisecond), 10*time.Millisecond, func(context.Context) (time.Time, error) {
		count++
		if count < 8 {
			return time.Now().Add(60 * time.Millisecond), nil
		}
		return time.Time{}, &requestError{StatusCode: 403}
	}, nil)
	select {
	case <-stop:
		if count < 8 {
			t.Fatal("stopped before revocation")
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("revocation did not stop execution")
	}
}

func TestLDAPExecutionControlOnlyOnTaskRoutes(t *testing.T) {
	c := NewClient("http://localhost")
	c.executionControls.Store("current", executionControl{Token: "mlc_current"})
	for path, want := range map[string]string{
		"/api/daemon/tasks/current/context-receipt":                   "mlc_current",
		"/api/daemon/tasks/current/rate-limits":                       "mlc_current",
		"/api/daemon/tasks/current/supplements/comment/ack":           "mlc_current",
		"/api/daemon/runtimes/rt/tasks/current/skill-bundles/resolve": "mlc_current",
		"/api/daemon/tasks/other/context-receipt":                     "daemon",
		"/api/daemon/tasks/current/process-cleanup-confirmed":         "daemon",
		"/api/daemon/tasks/current/gc-check":                          "daemon",
		"/api/daemon/workspaces/ws/gc-check":                          "daemon",
		"/api/tasks/current/messages":                                 "daemon",
		"/api/daemon/tasks/other/tasks/current/usage":                 "daemon",
		"/api/daemon/workspaces/ws/repos?next=/tasks/current/status":  "daemon",
	} {
		if got := c.controlForPath(path, "daemon"); got != want {
			t.Errorf("%s selected the wrong credential", path)
		}
	}
}
