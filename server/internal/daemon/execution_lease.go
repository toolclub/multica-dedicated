package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const executionLeaseTTL = 15 * time.Second
const executionLeaseRenewEvery = 3 * time.Second

// executionLeaseGrace bounds how long a run may keep going after the server's
// lease deadline passes without a successful renewal.
//
// Without it, any gap longer than the 15s TTL kills a healthy run — and the
// server re-validates the employee on every renewal while its own 5s reconcile
// cancels revoked work, so the lease is a second gate, not the only one. A
// flaky link or a client that stalls while its WebSocket reconnects must not
// be able to stop a running agent on its own; only a sustained failure does.
// Variable so tests can shrink it.
var executionLeaseGrace = 45 * time.Second

// leaseStopReason explains why the lease watcher stopped a run. The distinction
// matters for the terminal task reason: a server that refuses the lease means
// the run was revoked or already finalized, while a lapsed lease means the
// client could not reach the server in time.
type leaseStopReason string

const (
	leaseStopRejected leaseStopReason = "authorization_rejected"
	leaseStopLapsed   leaseStopReason = "lease_lapsed"
)

type executionControl struct{ Token, Epoch string }

// controlForPath applies a capability only to the exact task segment. It must
// never replace another task's credential on a shared daemon client.
func (c *Client) controlForPath(path, fallback string) string {
	// Cleanup and GC reconcile prior runs as the daemon, even when a task
	// still has a live control token. Cleanup checks can outlive the lease.
	endpoint, _, _ := strings.Cut(path, "?")
	if strings.HasSuffix(endpoint, "/gc-check") || strings.HasSuffix(endpoint, "/process-cleanup-confirmed") {
		return fallback
	}
	parts := strings.Split(endpoint, "/")
	var taskID string
	switch {
	case len(parts) >= 6 && strings.HasPrefix(endpoint, "/api/daemon/tasks/"):
		taskID = parts[4]
	case len(parts) >= 8 && strings.HasPrefix(endpoint, "/api/daemon/runtimes/") && parts[5] == "tasks":
		taskID = parts[6]
	default:
		return fallback
	}
	if v, ok := c.executionControls.Load(taskID); ok {
		return v.(executionControl).Token
	}
	return fallback
}

func (c *Client) renewExecution(ctx context.Context, taskID string) (time.Time, error) {
	control, ok := c.executionControls.Load(taskID)
	if !ok {
		return time.Time{}, errors.New("missing execution capability")
	}
	expected := control.(executionControl)
	sent := time.Now()
	var resp struct {
		TaskID string `json:"task_id"`
		Epoch  string `json:"epoch"`
		TTL    int64  `json:"ttl_ms"`
	}
	ctx, cancel := context.WithTimeout(ctx, executionLeaseRenewEvery)
	defer cancel()
	if err := c.postJSONWithToken(ctx, "/api/daemon/tasks/"+taskID+"/authorization", expected.Token, map[string]string{}, &resp); err != nil {
		return time.Time{}, err
	}
	if resp.TaskID != taskID || resp.Epoch != expected.Epoch || resp.TTL <= 0 || resp.TTL > executionLeaseTTL.Milliseconds() {
		return time.Time{}, &requestError{StatusCode: 403, Body: "invalid execution authorization"}
	}
	// Anchor to request send time, never response receipt or the server clock.
	deadline := sent.Add(time.Duration(resp.TTL) * time.Millisecond)
	if !deadline.After(time.Now()) {
		return time.Time{}, fmt.Errorf("execution authorization already expired")
	}
	return deadline, nil
}

// watchExecutionLease keeps the deadline independent of a slow renewal call.
// Only one renewal is in flight and its context is bounded by the hard stop.
//
// A server that refuses the renewal (4xx) stops the run immediately: that is
// the server saying the task is finished or the employee was revoked. Anything
// else — a timeout, a 5xx, a client that could not send the request — only
// stops the run once the whole grace window passes without a successful
// renewal, so a transient network gap cannot kill healthy work. onStop, when
// set, receives the reason before the returned channel closes.
func watchExecutionLease(ctx context.Context, initial time.Time, renewEvery time.Duration, renew func(context.Context) (time.Time, error), onStop func(leaseStopReason)) <-chan struct{} {
	stop := make(chan struct{})
	// Keep a watcher's grace stable for its whole lifetime.
	grace := executionLeaseGrace
	go func() {
		deadline := initial
		hardStop := initial.Add(grace)
		timer := time.NewTimer(time.Until(hardStop))
		defer timer.Stop()
		ticker := time.NewTicker(renewEvery)
		defer ticker.Stop()
		stopWith := func(reason leaseStopReason) {
			if onStop != nil {
				onStop(reason)
			}
			close(stop)
		}
		type result struct {
			until time.Time
			err   error
		}
		results := make(chan result, 1)
		inFlight := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				stopWith(leaseStopLapsed)
				return
			case <-ticker.C:
				if inFlight {
					continue
				}
				inFlight = true
				requestCtx, cancel := context.WithDeadline(ctx, hardStop)
				go func() { defer cancel(); until, err := renew(requestCtx); results <- result{until, err} }()
			case response := <-results:
				inFlight = false
				var requestErr *requestError
				if errors.As(response.err, &requestErr) && requestErr.StatusCode >= 400 && requestErr.StatusCode < 500 {
					stopWith(leaseStopRejected)
					return
				}
				if response.err == nil && response.until.After(deadline) {
					deadline = response.until
					if next := response.until.Add(grace); next.After(hardStop) {
						hardStop = next
						if !timer.Stop() {
							select {
							case <-timer.C:
							default:
							}
						}
						timer.Reset(time.Until(hardStop))
					}
				}
			}
		}
	}()
	return stop
}
