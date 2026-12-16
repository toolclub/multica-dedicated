package agents

import (
	"errors"
	"io/fs"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
)

const maxMemoryUploadBytes = uploadarchive.MaxUploadBytes

func isUploadArchive(name string) bool { return strings.EqualFold(path.Ext(name), ".zip") }

// A ZIP remains one opaque source and one job all the way to its runtime.
func parseMemoryUpload(filename string, raw []byte) (string, error) {
	if !validUploadPath(filename) || strings.Contains(filename, "/") {
		return "", problem(400, "memory_upload_invalid")
	}
	if len(raw) > maxMemoryUploadBytes {
		return "", problem(413, "memory_upload_too_large")
	}
	if isUploadArchive(filename) {
		if _, err := uploadarchive.Open(raw); err != nil {
			switch {
			case errors.Is(err, uploadarchive.ErrTooManyEntries):
				return "", problem(413, "memory_upload_too_many_files")
			case errors.Is(err, uploadarchive.ErrEntryTooLarge):
				return "", problem(413, "memory_upload_entry_too_large")
			case errors.Is(err, uploadarchive.ErrArchiveTooLarge):
				return "", problem(413, "memory_upload_uncompressed_too_large")
			case errors.Is(err, uploadarchive.ErrTooLarge):
				return "", problem(413, "memory_upload_too_large")
			default:
				return "", problem(400, "memory_upload_invalid")
			}
		}
		return "", nil
	}
	if !isMemoryDocument(filename) {
		return "", problem(400, "memory_upload_unsupported")
	}
	return parseMemoryText(filename, raw)
}

func validUploadPath(name string) bool {
	return name != "." && fs.ValidPath(name) && len(name) <= 512 &&
		!strings.ContainsAny(name, "\\:") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func isMemoryDocument(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".txt", ".md", ".markdown":
		return true
	}
	return false
}

func parseMemoryText(name string, data []byte) (string, error) {
	if len(data) > agentmemory.MaxContentBytes {
		return "", problem(413, "memory_upload_too_large")
	}
	content := strings.TrimPrefix(string(data), "\uFEFF")
	if !utf8.ValidString(content) || strings.TrimSpace(content) == "" || strings.IndexFunc(content, func(r rune) bool {
		return unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r'
	}) >= 0 {
		return "", problem(400, "memory_upload_invalid")
	}
	if finding := ScanText(name + "\n" + content); finding != "" && finding != "personal_absolute_path" {
		return "", problem(400, "private_content_detected")
	}
	return content, nil
}
