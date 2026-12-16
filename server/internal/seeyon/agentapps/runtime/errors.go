package appsruntime

import "errors"

var (
	ErrAccountBusy       = errors.New("account_busy")
	ErrCredentialCleanup = errors.New("credential_cleanup_failed")
)

// TaskAcquisitionFailure separates optional availability from unsafe cleanup.
func TaskAcquisitionFailure(err error) (code string, fatal bool) {
	switch {
	case errors.Is(err, ErrCredentialCleanup):
		return "credential_cleanup_failed", true
	case errors.Is(err, ErrAccountBusy):
		return "runtime_busy", false
	default:
		return "app_connection_unavailable", false
	}
}
