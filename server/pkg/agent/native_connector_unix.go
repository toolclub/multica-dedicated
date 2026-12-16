//go:build !windows

package agent

// NativeConnectorInvocation preserves native executables and POSIX launchers.
func NativeConnectorInvocation(executable string, args []string) (string, []string) {
	return executable, args
}
