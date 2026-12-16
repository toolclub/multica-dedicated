package uploadarchive

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
)

// PrimaryForBackup identifies a literal backup copy only when one unambiguous
// primary exists under the folder containing the backup tree. Two primary
// files in different campaigns always keep their separate identities.
func (a *Archive) PrimaryForBackup(ctx context.Context, name string) (string, error) {
	f := a.files[name]
	if f == nil {
		return "", ErrMissing
	}
	prefix, backup := backupPrefix(name)
	if !backup {
		return name, nil
	}
	var primary *zip.File
	for _, candidate := range a.paths {
		other := a.files[candidate]
		if !strings.HasPrefix(candidate, prefix) || f.UncompressedSize64 != other.UncompressedSize64 || f.CRC32 != other.CRC32 {
			continue
		}
		if _, copy := backupPrefix(candidate); copy {
			continue
		}
		if primary != nil {
			return name, nil
		}
		primary = other
	}
	if primary == nil {
		return name, nil
	}
	original, err := fileDigest(ctx, primary)
	if err != nil {
		if errors.Is(err, ErrTooLarge) {
			return name, err
		}
		// A damaged potential primary cannot disambiguate a valid backup.
		return name, ctx.Err()
	}
	copyDigest, err := fileDigest(ctx, f)
	if err != nil {
		if errors.Is(err, ErrTooLarge) {
			return name, err
		}
		return name, ctx.Err()
	}
	if original == copyDigest {
		return primary.Name, nil
	}
	return name, nil
}

func backupPrefix(path string) (string, bool) {
	parts := strings.Split(path, "/")
	for i, dir := range parts[:len(parts)-1] {
		label := strings.ToLower(strings.TrimLeft(dir, "0123456789-_. "))
		switch label {
		case "backup", "backups", "备份", "原文备份":
			prefix := ""
			if i > 0 {
				prefix = strings.Join(parts[:i], "/") + "/"
			}
			return prefix, true
		}
	}
	return "", false
}

func fileDigest(ctx context.Context, f *zip.File) ([32]byte, error) {
	var digest [32]byte
	if f.UncompressedSize64 > uint64(maxEntryUncompressedBytes) {
		return digest, ErrTooLarge
	}
	reader, err := f.Open()
	if err != nil {
		return digest, err
	}
	defer reader.Close()
	h := sha256.New()
	if _, err = io.Copy(h, newBoundedReader(ctx, reader, maxEntryUncompressedBytes)); err != nil {
		return digest, err
	}
	copy(digest[:], h.Sum(nil))
	return digest, nil
}
