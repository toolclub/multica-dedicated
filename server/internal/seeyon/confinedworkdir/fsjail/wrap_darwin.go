//go:build darwin

package fsjail

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func Supported() error {
	if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
		return fmt.Errorf("限定目录: 这台 Mac 没有 sandbox-exec，无法限制目录: %w", err)
	}
	return nil
}

func ApplyAndExec(_ []string) error {
	return fmt.Errorf("限定目录: macOS 不使用 landlock helper")
}

func apply(cmd *exec.Cmd, spec Spec) error {
	profile, err := darwinProfile(spec)
	if err != nil {
		return err
	}
	const sandboxExec = "/usr/bin/sandbox-exec"
	args := append([]string{sandboxExec, "-p", profile, "--", cmd.Path}, cmd.Args[1:]...)
	cmd.Path = sandboxExec
	cmd.Args = args
	return nil
}

// darwinProfile builds a Seatbelt profile.
//
// Current macOS aborts sandbox-exec when a profile uses `(deny default)` or
// denies the filesystem root itself. The profile therefore starts from allow
// default, then denies the trees that hold user data and other working
// directories, then re-allows only this run's directory, its private env, and
// the temp directories a CLI needs. Later rules win.
func darwinProfile(spec Spec) (string, error) {
	writable, err := existingDirs(append([]string{spec.Root}, spec.Writable...))
	if err != nil {
		return "", err
	}
	writable, err = seatbeltResolvedPaths(writable)
	if err != nil {
		return "", err
	}
	readOnly, err := seatbeltResolvedPaths(optionalExistingDirs(spec.ReadOnly))
	if err != nil {
		return "", err
	}
	writableFiles, err := seatbeltResolvedPaths(existingFiles(spec.WritableFiles))
	if err != nil {
		return "", err
	}
	hidden := optionalExistingDirs([]string{"/Users", "/Volumes", "/home"})
	noWrite := optionalExistingDirs([]string{
		"/usr", "/bin", "/sbin", "/opt", "/usr/local",
		"/System", "/Library", "/Applications", "/private", "/etc",
	})
	temps := optionalExistingDirs([]string{"/private/tmp", "/tmp", "/private/var/folders"})

	var b strings.Builder
	b.WriteString("(version 1)\n")
	b.WriteString("(allow default)\n")
	writeSeatbeltRule(&b, "(deny file-read* file-write*", hidden)
	writeSeatbeltRule(&b, "(deny file-write*", noWrite)
	writeSeatbeltRule(&b, "(allow file-read* file-write*", append(writable, temps...))
	writeSeatbeltLiterals(&b, "(allow file-read* file-write*", writableFiles)
	writeSeatbeltRule(&b, "(allow file-read*", readOnly)
	// Node canonicalizes its executable and module paths with ancestor lstat.
	// Permit only metadata on those ancestors, never directory listings/data.
	var ancestors []string
	paths := append(append([]string{}, writable...), readOnly...)
	paths = append(paths, writableFiles...)
	for _, path := range paths {
		for parent := filepath.Dir(path); parent != "/" && parent != "."; parent = filepath.Dir(parent) {
			ancestors = append(ancestors, parent)
		}
	}
	writeSeatbeltLiterals(&b, "(allow file-read-metadata", ancestors)
	return b.String(), nil
}

func writeSeatbeltLiterals(b *strings.Builder, verb string, paths []string) {
	if len(paths) == 0 {
		return
	}
	b.WriteString(verb)
	b.WriteString("\n")
	seen := map[string]struct{}{}
	for _, path := range paths {
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		fmt.Fprintf(b, "    (literal %q)\n", path)
	}
	b.WriteString(")\n")
}

func existingFiles(paths []string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}
	return out
}

func writeSeatbeltRule(b *strings.Builder, verb string, paths []string) {
	if len(paths) == 0 {
		return
	}
	b.WriteString(verb)
	b.WriteString("\n")
	seen := map[string]struct{}{}
	for _, path := range paths {
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		fmt.Fprintf(b, "    (subpath %q)\n", path)
	}
	b.WriteString(")\n")
}

func optionalExistingDirs(paths []string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}
	return out
}

// Seatbelt matches canonical targets; keep the alias for traversal as well.
// Resolve only explicit grants, never their parent directories or siblings.
func seatbeltResolvedPaths(paths []string) ([]string, error) {
	out := append([]string(nil), paths...)
	home, _ := os.UserHomeDir()
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	for _, path := range paths {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, fmt.Errorf("resolve confined CLI path %q: %w", path, err)
		}
		if real == path {
			continue
		}
		// A misconfigured config/tool symlink must not grant the whole home/root.
		if real == "/" || (home != "" && Within(home, real)) {
			return nil, fmt.Errorf("confined CLI symlink %q resolves to an overly broad directory", path)
		}
		out = append(out, real)
	}
	return out, nil
}
