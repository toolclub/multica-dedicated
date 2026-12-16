package agents

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
)

type uploadFixture struct{ name, text string }

func uploadZIP(t *testing.T, items []uploadFixture) []byte {
	t.Helper()
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	for _, item := range items {
		out, err := writer.Create(item.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := out.Write([]byte(item.text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestMemoryUploadKeepsWholeArchiveForRuntime(t *testing.T) {
	items := []uploadFixture{{"folder/复盘.md", strings.Repeat("x", 45<<10)}, {"folder/图.png", "binary"}}
	for i := 0; i < 300; i++ {
		items = append(items, uploadFixture{fmt.Sprintf("nested/folder/%d.txt", i), "value"})
	}
	content, err := parseMemoryUpload("月报.zip", uploadZIP(t, items))
	if err != nil || content != "" {
		t.Fatalf("archive should be queued intact: %v", err)
	}
	content, err = parseMemoryUpload("零散笔记.markdown", []byte("\uFEFF复盘"))
	if err != nil || content != "复盘" {
		t.Fatal("standalone UTF-8 BOM handling failed")
	}
}

func TestMemoryUploadRejectsInvalidZipAndOversizeInputs(t *testing.T) {
	for _, data := range [][]byte{[]byte("not a zip"), make([]byte, (1<<20)+1), uploadZIP(t, []uploadFixture{{"../outside.md", "x"}})} {
		if _, err := parseMemoryUpload("bundle.zip", data); err == nil {
			t.Fatal("invalid archive accepted")
		}
	}
	if _, err := parseMemoryUpload("doc.md", make([]byte, (32<<10)+1)); err == nil {
		t.Fatal("oversized standalone document accepted")
	}
	tooMany := make([]uploadFixture, 0, uploadarchive.MaxArchiveEntries+1)
	for i := 0; i <= uploadarchive.MaxArchiveEntries; i++ {
		tooMany = append(tooMany, uploadFixture{fmt.Sprintf("d/%04d.md", i), "ok"})
	}
	_, err := parseMemoryUpload("many.zip", uploadZIP(t, tooMany))
	var api *APIError
	if !errors.As(err, &api) || api.Status != 413 || api.Code != "memory_upload_too_many_files" {
		t.Fatalf("expected 413 memory_upload_too_many_files for oversized entry count, got %v", err)
	}
	bigEntry := strings.Repeat("a", uploadarchive.MaxEntryUncompressedBytes+1)
	_, err = parseMemoryUpload("entry-big.zip", uploadZIP(t, []uploadFixture{{"big.md", bigEntry}}))
	if !errors.As(err, &api) || api.Status != 413 || api.Code != "memory_upload_entry_too_large" {
		t.Fatalf("expected 413 memory_upload_entry_too_large for oversized entry, got %v", err)
	}
	chunk := strings.Repeat("b", 12<<20)
	_, err = parseMemoryUpload("total-big.zip", uploadZIP(t, []uploadFixture{{"1.md", chunk}, {"2.md", chunk}, {"3.md", chunk}}))
	if !errors.As(err, &api) || api.Status != 413 || api.Code != "memory_upload_uncompressed_too_large" {
		t.Fatalf("expected 413 memory_upload_uncompressed_too_large for oversized archive, got %v", err)
	}
}
