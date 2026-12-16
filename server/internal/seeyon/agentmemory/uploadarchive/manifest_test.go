package uploadarchive

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func manifestForTest(t *testing.T, text string) Manifest {
	t.Helper()
	a, err := Open(zipBytes(t, entry{name: "campaign/notes.md", body: []byte(text)}))
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.Manifest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestManifestDisjointChangesExcludeOtherActivities(t *testing.T) {
	first := "活动甲：阈值 31\n"
	changedFirst := "活动甲：阈值 35\n"
	other := "# 活动乙\n其余活动不能套入这项规则。\n\n"
	last := "活动丙：关闭。\n"
	changedLast := "活动丙：开放。\n"
	old := manifestForTest(t, first+other+last)["campaign/notes.md"]
	next := manifestForTest(t, changedFirst+other+changedLast)["campaign/notes.md"]
	want := []ByteRange{{Start: 0, End: int64(len(changedFirst))}, {Start: int64(len(changedFirst + other)), End: int64(len(changedFirst + other + changedLast))}}
	if got := next.ChangedRanges(old); !slices.Equal(got, want) {
		t.Fatalf("wanted %v, got %v", want, got)
	}
}

func TestManifestLargeSourcesRemainUsableWithoutLineIndex(t *testing.T) {
	data := strings.Repeat("abcde\n", 30000)
	old := manifestForTest(t, data)["campaign/notes.md"]
	next := manifestForTest(t, data+"end")["campaign/notes.md"]
	if old.Digest == next.Digest || next.ChangedRanges(old) != nil {
		t.Fatal("large source must fall back to whole changed file")
	}
}

func TestManifestRenameRequiresDistinctStrongEvidence(t *testing.T) {
	h := func(x string) FileStamp { return FileStamp{Digest: x} }
	prev := Manifest{"alpha/1": h("same"), "alpha/2": h("2"), "alpha/3": h("3")}
	next := Manifest{"alpha/1": h("same"), "alpha/2": h("2"), "alpha/3": h("changed")}
	if !next.SameTree(prev) {
		t.Fatal("unique stable rooted tree lost")
	}
	for _, x := range []Manifest{{"beta/1": h("same"), "beta/2": h("2"), "beta/3": h("changed")}, {"alpha/1": h("same"), "alpha/2": h("changed"), "alpha/3": h("another")}} {
		if x.SameTree(prev) {
			t.Fatal("unrelated campaign recognized as a rename")
		}
	}
}

func TestManifestIgnoresUnusableContentAndHonorsCancellation(t *testing.T) {
	raw := zipBytes(t, entry{name: "bad.txt", body: []byte("damaged member")}, entry{name: "good.md", body: []byte("verified content")})
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	offset, err := z.File[0].DataOffset()
	if err != nil {
		t.Fatal(err)
	}
	raw[offset] ^= 0xff
	a, err := Open(raw)
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.Manifest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m["bad.txt"].Digest == "" || m["bad.txt"].TextDigest != "" || len(m["good.md"].Lines) == 0 {
		t.Fatal("unreadable member prevented usable manifest")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = a.Manifest(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
