package promptcontext

import (
	"fmt"
	"os"
	"path/filepath"
)

// Field names are daemon-defined filenames. Supply fields in priority order.
type Field struct{ Name, Text string }

// Overflow selects the complete fields that do not fit the inline budget.
func Overflow(fields []Field) []Field {
	const fieldLimit = 8 << 10
	remaining := 16 << 10
	var overflow []Field
	for _, f := range fields {
		if len(f.Text) <= fieldLimit && len(f.Text) <= remaining {
			remaining -= len(f.Text)
		} else {
			overflow = append(overflow, f)
		}
	}
	return overflow
}

// Offload writes complete oversized fields to the private locked task temp directory.
// Its lifecycle covers start failures, normal teardown and crash recovery.
func Offload(tempDir string, fields []Field) (string, map[string]string, error) {
	dir := ""
	refs := make(map[string]string)
	for _, f := range Overflow(fields) {
		if !filepath.IsLocal(f.Name) || f.Name == "." || filepath.Base(f.Name) != f.Name {
			return "", nil, fmt.Errorf("invalid context filename %q", f.Name)
		}
		if dir == "" {
			dir = filepath.Join(tempDir, "context")
			if err := os.Mkdir(dir, 0700); err != nil {
				return "", nil, err
			}
		}
		if err := os.WriteFile(filepath.Join(dir, f.Name), []byte(f.Text), 0600); err != nil {
			return "", nil, err
		}
		refs[f.Name] = fmt.Sprintf("%s (%d bytes) in the current task context directory", f.Name, len(f.Text))
	}
	return dir, refs, nil
}
