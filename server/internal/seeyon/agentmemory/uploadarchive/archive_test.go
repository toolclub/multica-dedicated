package uploadarchive

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

type entry struct {
	name string
	body []byte
	mode os.FileMode
}

func zipBytes(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.mode != 0 {
			h.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestArchiveOriginalAndNestedSources(t *testing.T) {
	quote1 := "同一仓库的出库单连续重传两次只记账一次。"
	quote2 := "换班后先重新核对库位，再生成拣货单。"
	var entries []entry
	for i := 0; i < 260; i++ {
		entries = append(entries, entry{name: fmt.Sprintf("month/%d.txt", i), body: []byte("simple")})
	}
	prefix := strings.Repeat("a", scanBytes-7)
	body := prefix + quote1 + strings.Repeat("文", scanBytes+1) + quote2
	path := "month/周五/复盘.log"
	entries = append(entries, entry{name: path, body: []byte(body)}, entry{name: "images/binary.png", body: []byte{0, 0xff}})
	raw := zipBytes(t, entries...)
	a, err := Open(raw)
	if err != nil {
		t.Fatal(err)
	}
	paths := a.Paths()
	if len(paths) != len(entries) || !slices.IsSorted(paths) {
		t.Fatal("incomplete archive directory")
	}
	paths[0] = "mutated"
	if a.Paths()[0] == "mutated" {
		t.Fatal("caller mutated archive")
	}
	ctx := context.Background()
	if err := a.VerifyAll(ctx, map[string][]string{path: {quote1, quote2}}); err != nil {
		t.Fatal(err)
	}
	contextByQuote, err := a.EvidenceContexts(ctx, path, []string{quote1})
	evidence := contextByQuote[quote1]
	if err != nil || !strings.Contains(evidence, quote1) || len(evidence) > 2*contextBytes+len(quote1) || !utf8.ValidString(evidence) {
		t.Fatal("invalid evidence context", err)
	}
	partial, err := a.EvidenceContexts(ctx, path, []string{quote2, "an invented rule"})
	if !errors.Is(err, ErrEvidence) || len(partial) != 1 || !strings.Contains(partial[quote2], quote2) {
		t.Fatal("supported source context lost", err)
	}
	if err := a.VerifyAll(ctx, map[string][]string{path: {quote2, "an invented rule"}}); !errors.Is(err, ErrEvidence) {
		t.Fatal("partial report accepted", err)
	}
	if err := a.VerifyAll(ctx, map[string][]string{path: {"an invented rule"}}); !errors.Is(err, ErrEvidence) {
		t.Fatalf("wrong quote accepted: %v", err)
	}
	if err := a.VerifyAll(ctx, map[string][]string{"month/0.txt": {quote1}}); !errors.Is(err, ErrEvidence) {
		t.Fatalf("wrong source accepted: %v", err)
	}
	if err := a.VerifyAll(ctx, map[string][]string{"not-found.md": {quote1}}); !errors.Is(err, ErrMissing) {
		t.Fatalf("absent path accepted: %v", err)
	}
	if _, _, err := a.ReadWindow(ctx, "images/binary.png", 0, 20); !errors.Is(err, ErrNotText) {
		t.Fatalf("binary returned as text: %v", err)
	}
	var joined []byte
	for {
		b, eof, err := a.ReadWindow(ctx, path, int64(len(joined)), 29*1024)
		if err != nil || !utf8.Valid(b) || len(b) > 29*1024 {
			t.Fatalf("invalid paging %v", err)
		}
		joined = append(joined, b...)
		if eof {
			break
		}
	}
	if string(joined) != body {
		t.Fatal("window pagination changed source")
	}

}
func TestArchiveRejectsUnsafeDirectoryAndCancellation(t *testing.T) {
	for _, entries := range [][]entry{
		{{name: "../outside.md"}}, {{name: "sub\\path"}}, {{name: "/abs"}}, {{name: "x", mode: os.ModeSymlink | 0777}},
		{{name: "a"}, {name: "a"}}, {{name: "a"}, {name: "a/b.md"}}, {{name: "a/b.md"}, {name: "a", mode: os.ModeNamedPipe}},
		{{name: "secrets/token=actual-password.txt"}}, {{name: "x\n.md"}},
	} {
		if _, err := Open(zipBytes(t, entries...)); err == nil {
			t.Fatalf("accepted unsafe entry set with first name %q", entries[0].name)
		}
	}
	if _, err := Open(make([]byte, MaxUploadBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatal("accepted oversized upload", err)
	}
	a, err := Open(zipBytes(t, entry{name: "text", body: []byte("合规的文本")}))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = a.ReadWindow(context.Background(), "text", 1, 4); !errors.Is(err, ErrWindow) {
		t.Fatal("an offset in the middle of a rune must not mark the source as non-text", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := a.ReadWindow(ctx, "text", 0, 20); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := a.VerifyAll(ctx, map[string][]string{"text": {"文本"}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestArchiveDefersMemberContentValidationUntilRead(t *testing.T) {
	vm := zipBytes(t, entry{name: "bad.txt", body: []byte("bad member")}, entry{name: "good.md", body: []byte("another good member")})
	z, err := zip.NewReader(bytes.NewReader(vm), int64(len(vm)))
	if err != nil {
		t.Fatal(err)
	}
	pos, err := z.File[0].DataOffset()
	if err != nil {
		t.Fatal(err)
	}
	vm[pos] ^= 0xff
	a, err := Open(vm)
	if err != nil {
		t.Fatalf("acceptance should only inspect metadata: %v", err)
	}
	ctx := context.Background()
	if err := a.VerifyAll(ctx, map[string][]string{"good.md": {"good member"}}); err != nil {
		t.Fatalf("uncited member affected independent verification: %v", err)
	}
	if err := a.VerifyAll(ctx, map[string][]string{"bad.txt": {"bad member"}}); err == nil {
		t.Fatal("corrupt cited source accepted")
	}
}

func TestArchiveDoesNotLimitUncompressedInputToUploadBudget(t *testing.T) {
	source := strings.Repeat("reconciliation notes\n", 2*MaxUploadBytes/21) + "A final recorded exception."
	raw := zipBytes(t, entry{name: "nested/long.txt", body: []byte(source)})
	if len(source) <= MaxUploadBytes || len(raw) >= MaxUploadBytes {
		t.Fatal("invalid fixture")
	}
	a, err := Open(raw)
	if err != nil {
		t.Fatal(err)
	}
	contextByQuote, err := a.EvidenceContexts(context.Background(), "nested/long.txt", []string{"A final recorded exception."})
	s := contextByQuote["A final recorded exception."]
	if err != nil || !strings.HasSuffix(s, "A final recorded exception.") {
		t.Fatal("late evidence in compressed source lost", err)
	}
}

func TestArchiveReadableBeforeAnySelectedWindow(t *testing.T) {
	ctx := context.Background()
	privatePath := "nested/settings.txt"
	raw := zipBytes(t,
		entry{name: privatePath, body: []byte(strings.Repeat("a", scanBytes-6) + "\npass" + "word = sensitive-fixture-value\n" + strings.Repeat("x", scanBytes))},
		entry{name: "good.txt", body: []byte("reviewing a checkout in /home/operator/work using the shell variable $VARIABLE")},
		entry{name: "binary.dat", body: []byte{0, 1}},
	)
	a, err := Open(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.CheckReadable(ctx, privatePath); !errors.Is(err, ErrPrivate) {
		t.Fatal("credential in another page allowed", err)
	}
	if err = a.CheckReadable(ctx, "good.txt"); err != nil {
		t.Fatal("ordinary private path rejected", err)
	}
	if err = a.CheckReadable(ctx, "binary.dat"); !errors.Is(err, ErrNotText) {
		t.Fatal("binary source allowed", err)
	}
}

func TestChangedWindowSeeksByOriginalUTF8OffsetsAndKeepsCitationLocal(t *testing.T) {
	const quote = "复称签字后，差值严格超过 35 克才转复核。"
	const markerA = "Spring campaign."
	const markerB = "Winter campaign."
	const unchanged = "保留门店未退款的订单。"
	intro := markerA + quote + unchanged + strings.Repeat("体", 14000) + markerB
	value := int64(len(intro) + strings.Index(quote, "35"))
	text := intro + quote + strings.Repeat("补", 1000) + unchanged
	path := "嵌套/周会.md"
	z, err := Open(zipBytes(t, entry{name: path, body: []byte(text)}))
	if err != nil {
		t.Fatal(err)
	}
	ranges := []ByteRange{{Start: value, End: value + 2}}
	page, start, _, end, err := z.ReadChangedWindow(context.Background(), path, 0, 16<<10, ranges)
	if err != nil || !end || !utf8.Valid(page) || !strings.Contains(string(page), markerB+quote) || strings.Contains(string(page), markerA) || strings.Contains(string(page), unchanged) || start < 32<<10 {
		t.Fatalf("wrong edit window: start=%d, eof=%v, error=%v", start, end, err)
	}
	hits, err := z.EvidenceContextsInRanges(context.Background(), path, []string{quote, unchanged}, ranges)
	if !errors.Is(err, ErrEvidence) || len(hits) != 1 || !strings.Contains(hits[quote], markerB) || strings.Contains(hits[quote], markerA) {
		t.Fatal("did not bind quote to edited occurrence", err)
	}
	if _, err = z.EvidenceContextsInRanges(context.Background(), path, []string{quote}, []ByteRange{}); !errors.Is(err, ErrEvidence) {
		t.Fatal("empty edit set expanded to entire file")
	}
	if _, err = z.EvidenceContextsInRanges(context.Background(), path, []string{quote}, []ByteRange{{-1, 1}}); !errors.Is(err, ErrWindow) {
		t.Fatal("invalid range accepted")
	}
}

func TestChangedWindowPagesOverUnchangedGaps(t *testing.T) {
	path := "test.txt"
	gap := strings.Repeat("间隔", 6000)
	text := "first" + gap + strings.Repeat("后", 3000) + gap + "last"
	z, err := Open(zipBytes(t, entry{name: path, body: []byte(text)}))
	if err != nil {
		t.Fatal(err)
	}
	ranges := []ByteRange{{0, 5}, {int64(5 + len(gap)), int64(5 + len(gap) + 9000)}, {int64(len(text) - 4), int64(len(text))}}
	var read strings.Builder
	for offset := int64(0); ; {
		data, start, next, eof, e := z.ReadChangedWindow(context.Background(), path, offset, 411, ranges)
		if e != nil || !utf8.Valid(data) || (len(data) > 0 && text[start:start+int64(len(data))] != string(data)) || !eof && next <= offset {
			t.Fatalf("offset %d failed (%d,%d,%v): %v", offset, start, next, eof, e)
		}
		read.Write(data)
		if eof {
			break
		}
		offset = next
	}
	got := read.String()
	if strings.Contains(got, gap) || !strings.Contains(got, strings.Repeat("后", 3000)) || !strings.HasPrefix(got, "first") || !strings.HasSuffix(got, "last") {
		t.Fatalf("edit coverage mismatch, %d bytes", len(got))
	}
}

func TestCanonicalBackupKeepsIndependentActivities(t *testing.T) {
	text := []byte("Use the same API to route each independent campaign.")
	primaryA, primaryB := "campaign/A/rule.md", "campaign/B/rule.md"
	backupA := "campaign/A/99-原文备份/rule.md"
	unknown := "backup/rule.md"
	z, err := Open(zipBytes(t, entry{name: primaryA, body: text}, entry{name: primaryB, body: text}, entry{name: backupA, body: text}, entry{name: unknown, body: text}))
	if err != nil {
		t.Fatal(err)
	}
	for from, want := range map[string]string{primaryA: primaryA, primaryB: primaryB, backupA: primaryA, unknown: unknown} {
		got, err := z.PrimaryForBackup(context.Background(), from)
		if err != nil || got != want {
			t.Fatal(from, got, want, err)
		}
	}
}

func patchCentralDirUncompressedSize(t *testing.T, raw []byte, newSize uint32) []byte {
	t.Helper()
	out := slices.Clone(raw)
	// Locate End of Central Directory (PK\x05\x06) and walk Central Directory records (PK\x01\x02).
	eocd := bytes.LastIndex(out, []byte{0x50, 0x4b, 0x05, 0x06})
	if eocd < 0 || eocd+22 > len(out) {
		t.Fatal("missing EOCD")
	}
	cdOffset := int(binary.LittleEndian.Uint32(out[eocd+16:]))
	cdSize := int(binary.LittleEndian.Uint32(out[eocd+12:]))
	for pos := cdOffset; pos < cdOffset+cdSize; {
		if pos+46 > len(out) || binary.LittleEndian.Uint32(out[pos:]) != 0x02014b50 {
			t.Fatalf("invalid central directory record at %d", pos)
		}
		binary.LittleEndian.PutUint32(out[pos+24:], newSize)
		nameLen := int(binary.LittleEndian.Uint16(out[pos+28:]))
		extraLen := int(binary.LittleEndian.Uint16(out[pos+30:]))
		commentLen := int(binary.LittleEndian.Uint16(out[pos+32:]))
		pos += 46 + nameLen + extraLen + commentLen
	}
	return out
}

func TestArchiveRejectsExcessiveEntriesAndDecompressionBombs(t *testing.T) {
	ctx := context.Background()

	// 1. Entry count limit
	many := make([]entry, 0, MaxArchiveEntries+1)
	for i := 0; i <= MaxArchiveEntries; i++ {
		many = append(many, entry{name: fmt.Sprintf("f/%04d.md", i), body: []byte("ok")})
	}
	if _, err := Open(zipBytes(t, many...)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge for %d entries, got %v", len(many), err)
	}

	// 2. Declared total uncompressed limit across entries (3 x 16 MiB = 48 MiB > 32 MiB)
	tiny3 := zipBytes(t,
		entry{name: "a.md", body: []byte("a")},
		entry{name: "b.md", body: []byte("b")},
		entry{name: "c.md", body: []byte("c")},
	)
	if _, err := Open(patchCentralDirUncompressedSize(t, tiny3, uint32(MaxEntryUncompressedBytes))); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge for archive > 32MiB declared uncompressed, got %v", err)
	}

	// 3. Forged header DEFLATE bomb (> declared/allowed limit) stops immediately via zip.ErrFormat / ErrTooLarge
	prevLimit := maxEntryUncompressedBytes
	t.Cleanup(func() { maxEntryUncompressedBytes = prevLimit })
	const testLimit int64 = 64 << 10
	maxEntryUncompressedBytes = testLimit

	bombBody := bytes.Repeat([]byte("hello world line\n"), 4500) // ~76.5 KiB > 64 KiB
	raw := zipBytes(t,
		entry{name: "primary.md", body: bombBody},
		entry{name: "backup/primary.md", body: bombBody},
	)
	forged := patchCentralDirUncompressedSize(t, raw, uint32(testLimit))
	z, err := Open(forged)
	if err != nil {
		t.Fatalf("forged archive should open within declared bounds: %v", err)
	}
	stopped := func(err error) bool {
		return errors.Is(err, ErrTooLarge) || errors.Is(err, zip.ErrFormat)
	}
	if err := z.CheckReadable(ctx, "primary.md"); !stopped(err) {
		t.Fatalf("CheckReadable did not stop forged bomb: %v", err)
	}
	if _, err := z.Locate(ctx, "primary.md", []string{"missing quote"}, nil, nil); !stopped(err) {
		t.Fatalf("Locate did not stop forged bomb: %v", err)
	}
	if primary, err := z.PrimaryForBackup(ctx, "backup/primary.md"); err != nil && !stopped(err) || primary != "backup/primary.md" {
		t.Fatalf("PrimaryForBackup matched damaged/forged primary: primary=%q err=%v", primary, err)
	}
	if _, _, err := z.ReadWindow(ctx, "primary.md", testLimit-10, 4096); !stopped(err) {
		t.Fatalf("ReadWindow did not stop forged bomb: %v", err)
	}
	if _, err := io.ReadAll(newBoundedReader(ctx, bytes.NewReader(bombBody), testLimit)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("boundedReader did not stop oversized stream: %v", err)
	}

	// 4. Small aligned read on multibyte UTF-8 continuation bytes must not panic
	mb := zipBytes(t, entry{name: "utf8.md", body: []byte("测测测测")})
	mz, err := Open(mb)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = mz.readWindow(ctx, "utf8.md", 1, 2, true)
	if !errors.Is(err, ErrWindow) {
		t.Fatalf("expected ErrWindow on tiny misaligned window, got %v", err)
	}
}
