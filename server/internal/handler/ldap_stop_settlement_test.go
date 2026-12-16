package handler

import "testing"

// The daemon distinguishes a sustained lease lapse from a server-declared
// revocation, and only that specific marker is honored: an unknown or
// client-invented reason must keep the historic label so a terminal task never
// reads like a security decision it was not.
func TestLDAPStopSettlement(t *testing.T) {
	tests := []struct {
		name         string
		daemonReason string
		wantReason   string
		wantMessage  string
	}{
		{
			name:         "lease lapse is preserved",
			daemonReason: ldapLeaseLapsedReason,
			wantReason:   "ldap_execution_lease_lapsed",
			wantMessage:  "LDAP execution lease lapsed",
		},
		{
			name:         "older daemon sends nothing",
			daemonReason: "",
			wantReason:   "ldap_execution_stopped",
			wantMessage:  "LDAP execution stopped",
		},
		{
			name:         "unknown reason keeps the historic label",
			daemonReason: "some_future_reason",
			wantReason:   "ldap_execution_stopped",
			wantMessage:  "LDAP execution stopped",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			message, reason := ldapStopSettlement(tt.daemonReason)
			if reason != tt.wantReason || message != tt.wantMessage {
				t.Fatalf("ldapStopSettlement(%q) = (%q, %q), want (%q, %q)",
					tt.daemonReason, message, reason, tt.wantMessage, tt.wantReason)
			}
		})
	}
}

// The rejected marker (daemon.go reports it when the SERVER refused the
// lease) settles to the generic label, but RecordLDAPTaskCancellation's
// COALESCE keeps the precise reason the refusal already persisted — pinned
// by TestRecordLDAPTaskCancellationKeepsFirstReason below.
func TestLDAPStopSettlementRejectedMarker(t *testing.T) {
	message, reason := ldapStopSettlement("ldap_execution_rejected")
	if reason != "ldap_execution_stopped" || message != "LDAP execution stopped" {
		t.Fatalf("rejected settlement = (%q, %q)", message, reason)
	}
}
