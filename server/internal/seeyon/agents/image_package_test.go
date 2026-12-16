package agents

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

const imageFixturePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

func imagePackageFixture(t *testing.T) Package {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(imageFixturePNG)
	if err != nil {
		t.Fatal(err)
	}
	p := packageFixture()
	p.Format = ImagePackageFormat
	p.Files = append(p.Files, File{Path: "skills/useful-review/assets/diagram.png", Content: imageFixturePNG, Encoding: "base64", SHA256: Digest(data)})
	return p
}
func TestImagePackageValidationAndWireRoundtrip(t *testing.T) {
	p := imagePackageFixture(t)
	encoded, hash, err := EncodePackage(p)
	if err != nil || hash != Digest(encoded) {
		t.Fatalf("encode: %v", err)
	}
	var decoded Package
	if err = json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, file := range decoded.Files {
		data, err := CapabilityFileBytes(file)
		if err != nil || Digest(data) != file.SHA256 {
			t.Fatalf("byte mismatch: %v", err)
		}
	}
	for name, mutate := range map[string]func(*Package){
		"old format":       func(p *Package) { p.Format = PackageFormat },
		"missing encoding": func(p *Package) { p.Files[1].Encoding = "" },
		"unknown encoding": func(p *Package) { p.Files[1].Encoding = "utf8" },
		"encoded hash":     func(p *Package) { p.Files[1].SHA256 = Digest([]byte(p.Files[1].Content)) },
		"noncanonical":     func(p *Package) { p.Files[1].Content += "\n" },
		"script":           func(p *Package) { p.Files[1].Path = "skills/useful-review/file.js" },
		"svg":              func(p *Package) { p.Files[1].Path = "skills/useful-review/image.svg" },
		"mismatched type":  func(p *Package) { p.Files[1].Path = "skills/useful-review/image.jpg" },
		"oversize": func(p *Package) {
			p.Files[1].Content = base64.StdEncoding.EncodeToString(make([]byte, MaxImageBytes+1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := imagePackageFixture(t)
			mutate(&bad)
			if _, _, err := EncodePackage(bad); err == nil {
				t.Fatal("invalid image accepted")
			}
		})
	}
	// The encoded wire envelope, not just decoded bytes, must fit the package cap.
	data, _ := base64.StdEncoding.DecodeString(imageFixturePNG)
	data = append(data, make([]byte, 3<<20)...)
	p.Files[1].Content = base64.StdEncoding.EncodeToString(data)
	p.Files[1].SHA256 = Digest(data)
	another := p.Files[1]
	another.Path = "skills/useful-review/assets/second.png"
	p.Files = append(p.Files, another)
	if _, _, err = EncodePackage(p); err == nil {
		t.Fatal("oversized wire package accepted")
	}
}
func TestPublishImageRehashesDecodedBytesAndPersistsRelease(t *testing.T) {
	s, m, h := testService(t)
	input := selectionFixture()
	input.SourceID = NewID()
	response := callAPI(t, s, "POST", "/prepare", input)
	requireCode(t, response, 201)
	var op Operation
	if err := json.Unmarshal(response.Body.Bytes(), &op); err != nil {
		t.Fatal(err)
	}
	actWorker(h, op)
	p := imagePackageFixture(t)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "completed", Draft: &p}), 200)
	h.actor = Actor{UserID: testUser, WorkspaceID: testWorkspace, Human: true}
	p.Files[1].SHA256 = "edited draft hash"
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/publish", map[string]any{"approved": true, "draft": p}), 200)
	raw, _ := base64.StdEncoding.DecodeString(imageFixturePNG)
	if m.published == nil || m.published.Files[1].SHA256 != Digest(raw) {
		t.Fatal("image review rehashed base64 instead of bytes")
	}
	store, fx := plazaStoreFixture(t)
	storedOp := storeOperation(t, store, fx, "awaiting_review")
	release, err := store.Publish(context.Background(), storedOp, *m.published)
	if err != nil {
		t.Fatal(err)
	}
	storedOp, err = store.Operation(context.Background(), storedOp.ID)
	if err != nil {
		t.Fatal(err)
	}
	payload, _, _, err := store.Release(context.Background(), fx.WorkspaceID, storedOp.Selection.ListingID, release)
	if err != nil {
		t.Fatal(err)
	}
	var downloaded Package
	if err = json.Unmarshal(payload, &downloaded); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range downloaded.Files {
		if f.Encoding == "base64" {
			data, e := CapabilityFileBytes(f)
			if e != nil || !bytes.Equal(data, raw) {
				t.Fatal("stored image changed")
			}
			found = true
		}
	}
	if !found {
		t.Fatal("image missing from immutable release")
	}
}

func TestRasterSignaturesMatchExtensions(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	for _, ext := range []string{"png", "jpg", "jpeg", "gif"} {
		var b bytes.Buffer
		var err error
		switch ext {
		case "png":
			err = png.Encode(&b, img)
		case "jpg", "jpeg":
			err = jpeg.Encode(&b, img, nil)
		case "gif":
			err = gif.Encode(&b, img, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		file := File{Path: "skills/useful-review/assets/image." + ext, Encoding: "base64", Content: base64.StdEncoding.EncodeToString(b.Bytes())}
		got, err := CapabilityFileBytes(file)
		if err != nil || !bytes.Equal(got, b.Bytes()) {
			t.Fatalf("%s: %v", ext, err)
		}
		// Extension/signature validation must reject truncated headers and tails.
		file.Content = base64.StdEncoding.EncodeToString(b.Bytes()[:4])
		if _, err := CapabilityFileBytes(file); err == nil {
			t.Fatalf("truncated %s accepted", ext)
		}
	}
	// A bounded RIFF/VP8 header tests WebP container signature validation only.
	webp := []byte{'R', 'I', 'F', 'F', 12, 0, 0, 0, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' ', 0, 0, 0, 0}
	file := File{Path: "skills/useful-review/assets/image.webp", Encoding: "base64", Content: base64.StdEncoding.EncodeToString(webp)}
	if _, err := CapabilityFileBytes(file); err != nil {
		t.Fatal(err)
	}
	webp[4]++
	file.Content = base64.StdEncoding.EncodeToString(webp)
	if _, err := CapabilityFileBytes(file); err == nil {
		t.Fatal("invalid RIFF length accepted")
	}
}
