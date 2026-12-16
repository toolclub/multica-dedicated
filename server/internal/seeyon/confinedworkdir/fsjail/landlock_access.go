package fsjail

// Landlock ABI bits. Directory-only bits on a non-directory file descriptor
// make landlock_add_rule return EINVAL, which would fail every confined task
// once a CLI credential file such as ~/.claude.json is allowlisted.
const (
	landlockExecute   uint64 = 1 << 0
	landlockWriteFile uint64 = 1 << 1
	landlockReadFile  uint64 = 1 << 2
	landlockTruncate  uint64 = 1 << 14
)

func landlockAccessForKind(access uint64, isDir bool) uint64 {
	if isDir {
		return access
	}
	return access & (landlockExecute | landlockWriteFile | landlockReadFile | landlockTruncate)
}

// linuxBuiltinAccess reports whether path is one of the system locations a
// confined Linux process may use, and whether that location is writable.
// /usr/local is read-only so a manually installed toolchain can run. /proc is
// read-only: writing it is unused, and reading other processes' environ is a
// documented residual of landlock (rules cannot single out a pid).
func linuxBuiltinAccess(path string) (included, writable bool) {
	switch path {
	case "/tmp", "/dev":
		return true, true
	case "/proc", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/opt", "/usr/local", "/etc":
		return true, false
	default:
		return false, false
	}
}

func linuxBuiltinPaths() []string {
	return []string{
		"/usr", "/bin", "/sbin", "/lib", "/lib64", "/opt", "/usr/local", "/etc",
		"/dev", "/proc", "/tmp",
	}
}
