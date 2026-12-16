// Package secretbox provides authenticated symmetric encryption for
// secrets stored at rest — primarily Lark `app_secret` and any future
// per-tenant secret column that must not appear in plaintext in a DB
// dump (MUL-2671 §4.4).
//
// Construction: AES-256-GCM with a per-message 12-byte random nonce
// prepended to the ciphertext. GCM provides both confidentiality and
// integrity, so a tampered row decrypts to an error instead of
// silently garbled plaintext.
//
// Key: 32 bytes. Loaded from an env var as base64 (LoadKey). Rotation
// keeps the replaced key as a previous key (LoadPreviousKey): Seal uses
// only the current key, Open tries the current key first and then each
// previous key. Ciphertext carries no key id; GCM authentication makes a
// wrong key fail to open instead of yielding garbage, so trial decryption
// identifies the key.
package secretbox

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// KeySize is the required master-key length in bytes (AES-256).
const KeySize = 32

// ErrInvalidKey is returned by New when the key length is not KeySize.
var ErrInvalidKey = errors.New("secretbox: key must be 32 bytes")

// ErrCiphertextTooShort is returned when the input to Open is smaller
// than the nonce + GCM tag overhead.
var ErrCiphertextTooShort = errors.New("secretbox: ciphertext too short")

// Box encrypts with a current master key and decrypts with the current
// key or any previous key. Box instances are safe for concurrent use
// after construction — cipher.AEAD itself is goroutine-safe.
type Box struct {
	aead     cipher.AEAD
	previous []cipher.AEAD
}

// New constructs a Box that seals with key and also opens ciphertext
// sealed under any of previous. Callers should hold the returned *Box
// for the process lifetime; constructing it per request needlessly
// re-derives the AES round keys.
func New(key []byte, previous ...[]byte) (*Box, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	b := &Box{aead: aead}
	for _, k := range previous {
		prev, err := newAEAD(k)
		if err != nil {
			return nil, err
		}
		b.previous = append(b.previous, prev)
	}
	return b, nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, ErrInvalidKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secretbox: aes.NewCipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secretbox: cipher.NewGCM: %w", err)
	}
	return aead, nil
}

// Seal encrypts plaintext and returns nonce || ciphertext || tag. The
// nonce is randomly generated per call; callers must NOT cache or
// reuse the output as if it were deterministic (e.g. don't index a
// secret by its ciphertext — two Seal calls on the same plaintext
// produce different bytes).
func (b *Box) Seal(plaintext []byte) ([]byte, error) {
	return b.SealWithAAD(plaintext, nil)
}

// SealWithAAD is Seal with GCM additional data. The additional data is
// authenticated but not stored: Open must be given the same bytes, so a
// ciphertext bound to one row or tenant fails to open anywhere else.
func (b *Box) SealWithAAD(plaintext, additionalData []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("secretbox: read nonce: %w", err)
	}
	// b.aead.Seal appends ciphertext+tag to its first argument; we
	// pass `nonce` so the caller receives a single contiguous slice
	// laid out as nonce||ciphertext||tag, which Open then splits.
	return b.aead.Seal(nonce, nonce, plaintext, additionalData), nil
}

// Open reverses Seal, trying the current key and then each previous
// key. Returns ErrCiphertextTooShort, or the current key's
// authentication error (from GCM) if no key opens the input.
func (b *Box) Open(sealed []byte) ([]byte, error) {
	return b.OpenWithAAD(sealed, nil)
}

// OpenWithAAD reverses SealWithAAD given the same additional data, trying
// the current key and then each previous key.
func (b *Box) OpenWithAAD(sealed, additionalData []byte) ([]byte, error) {
	plaintext, _, err := b.open(sealed, additionalData)
	return plaintext, err
}

// SealedWithCurrent reports whether sealed opens under the current key.
// A re-encryption pass uses it to find rows still sealed under a
// previous key.
func (b *Box) SealedWithCurrent(sealed []byte) bool {
	_, current, err := b.open(sealed, nil)
	return err == nil && current
}

func (b *Box) open(sealed, additionalData []byte) (plaintext []byte, current bool, err error) {
	ns := b.aead.NonceSize()
	if len(sealed) < ns+b.aead.Overhead() {
		return nil, false, ErrCiphertextTooShort
	}
	nonce, ciphertext := sealed[:ns], sealed[ns:]
	plaintext, err = b.aead.Open(nil, nonce, ciphertext, additionalData)
	if err == nil {
		return plaintext, true, nil
	}
	for _, prev := range b.previous {
		if p, perr := prev.Open(nil, nonce, ciphertext, additionalData); perr == nil {
			return p, false, nil
		}
	}
	return nil, false, err
}

// LoadKey reads a base64-encoded 32-byte key from the given env var.
// Returns ErrInvalidKey if the decoded length is not KeySize. Empty
// env values are treated as "not configured" and surface as a clear
// error rather than silently using a zero key.
func LoadKey(envVar string) ([]byte, error) {
	raw := os.Getenv(envVar)
	if raw == "" {
		return nil, fmt.Errorf("secretbox: %s is not set", envVar)
	}
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("secretbox: %s is not valid base64: %w", envVar, err)
	}
	if len(key) != KeySize {
		return nil, fmt.Errorf("secretbox: %s decodes to %d bytes, expected %d", envVar, len(key), KeySize)
	}
	return key, nil
}

// ---------------------------------------------------------------------------
// Multi-key support (key rotation without invalidating stored ciphertext).
//
// Wire format: a ciphertext written by a Keyring carries a one-line ASCII
// header "MK01:<keyid>:" followed by the raw nonce||ct||tag from the named
// key, where <keyid> is the key's fingerprint (see keyFingerprint). Data written by a plain single-key Box (the pre-rotation format, and
// everything sealed before this change) has no header; a Keyring treats
// headerless input as v0 and tries the primary key first, then the rest —
// so rotation is: add the new key as primary, keep the old ones listed,
// re-encrypt lazily or by batch job, then drop the old ids.
//
// A plain Box continues to read ONLY headerless data, which is exactly its
// single-key contract; call sites that never construct a Keyring are
// unaffected. by AI.Coding

// mkHeaderPrefix marks multi-key ciphertext ("MK01:<keyid>:").
const mkHeaderPrefix = "MK01:"

// Keyring is a Box-bound set of named keys: Seal uses primary, Open accepts
// any listed key plus legacy headerless data under any listed key.
type Keyring struct {
	primaryID string
	boxes     map[string]*Box
	// order keeps Open deterministic: primary first, then the rest in the
	// order given at construction (for v0 legacy tries).
	order []string
}

// keyFingerprint derives the STABLE id a key is stamped with: the first 8
// hex chars of its SHA-256. Ids must survive reconfiguration — a hardcoded
// alias like "current" would collide across rotations and make pre-rotation
// ciphertext unreadable after the key behind the alias changes. The
// fingerprint is derived from key material, never secret on its own (it is
// a truncation of a hash, not the key).
func keyFingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:4])
}

// NewKeyring builds a keyring. primaryID names which entry of keys seals new
// data; the NAMES are configuration aliases only — every key is stored and
// stamped by its fingerprint, so the same key material keeps the same id no
// matter which alias it was configured under. keys must be non-empty and
// contain primaryID.
func NewKeyring(primaryID string, keys map[string][]byte) (*Keyring, error) {
	if len(keys) == 0 {
		return nil, errors.New("secretbox: keyring needs at least one key")
	}
	primary, ok := keys[primaryID]
	if !ok {
		return nil, fmt.Errorf("secretbox: primary key id %q not in key set", primaryID)
	}
	primaryFP := keyFingerprint(primary)
	kr := &Keyring{primaryID: primaryFP, boxes: map[string]*Box{}}
	for _, key := range keys {
		fp := keyFingerprint(key)
		if _, dup := kr.boxes[fp]; dup {
			// Two configured keys sharing a fingerprint is either a
			// duplicated env entry (harmless but worth surfacing) or a
			// collision; refuse rather than silently drop one.
			return nil, fmt.Errorf("secretbox: duplicate key fingerprint %s in keyring", fp)
		}
		box, err := New(key)
		if err != nil {
			return nil, fmt.Errorf("secretbox: key %s: %w", fp, err)
		}
		kr.boxes[fp] = box
	}
	// Deterministic secondary order for legacy v0 tries: sorted fingerprints,
	// primary first, no duplicates.
	ids := make([]string, 0, len(kr.boxes))
	for fp := range kr.boxes {
		ids = append(ids, fp)
	}
	sort.Strings(ids)
	kr.order = append([]string{primaryFP}, ids...)
	for i := 1; i < len(kr.order); i++ {
		if kr.order[i] == primaryFP {
			kr.order = append(kr.order[:i], kr.order[i+1:]...)
			break
		}
	}
	return kr, nil
}

// LoadKeyring reads the primary from envVar (base64 32 bytes) and optional
// previous keys from envVar_PREVIOUS_IDS / envVar_PREVIOUS_KEY_<ID>
// (comma-separated ids; each its base64 32-byte key). With no previous keys
// configured it still returns a Keyring — sealing tags everything with the
// key id so later rotation stays non-breaking.
func LoadKeyring(envVar string) (*Keyring, error) {
	keys := map[string][]byte{}
	primary, err := LoadKey(envVar)
	if err != nil {
		return nil, err
	}
	keys["current"] = primary
	if prevIDsRaw := os.Getenv(envVar + "_PREVIOUS_IDS"); prevIDsRaw != "" {
		for _, id := range strings.Split(prevIDsRaw, ",") {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			prev, err := LoadKey(envVar + "_PREVIOUS_KEY_" + id)
			if err != nil {
				return nil, fmt.Errorf("secretbox: previous key %q: %w", id, err)
			}
			keys[id] = prev
		}
	}
	return NewKeyring("current", keys)
}

// Seal encrypts with the primary key and stamps the key-id header.
func (kr *Keyring) Seal(plaintext []byte) ([]byte, error) {
	sealed, err := kr.boxes[kr.primaryID].Seal(plaintext)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(mkHeaderPrefix)+len(kr.primaryID)+1+len(sealed))
	out = append(out, mkHeaderPrefix...)
	out = append(out, kr.primaryID...)
	out = append(out, ':')
	return append(out, sealed...), nil
}

// Open decrypts headered data with the named key and headerless (legacy)
// data by trying keys in deterministic order.
func (kr *Keyring) Open(sealed []byte) ([]byte, error) {
	if rest, id, ok := cutKeyHeader(sealed); ok {
		box, found := kr.boxes[id]
		if !found {
			return nil, fmt.Errorf("secretbox: key id %q not in keyring", id)
		}
		return box.Open(rest)
	}
	// Legacy v0 (no header): try each key in order.
	var lastErr error
	for _, id := range kr.order {
		pt, err := kr.boxes[id].Open(sealed)
		if err == nil {
			return pt, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = ErrCiphertextTooShort
	}
	return nil, lastErr
}

// PrimaryID reports the key id new ciphertext is stamped with.
func (kr *Keyring) PrimaryID() string { return kr.primaryID }

// cutKeyHeader splits "MK01:<keyid>:<rest>".
func cutKeyHeader(data []byte) (rest []byte, id string, ok bool) {
	if !bytes.HasPrefix(data, []byte(mkHeaderPrefix)) {
		return nil, "", false
	}
	after := data[len(mkHeaderPrefix):]
	colon := bytes.IndexByte(after, ':')
	if colon <= 0 {
		return nil, "", false
	}
	return after[colon+1:], string(after[:colon]), true
}

// PreviousKeySuffix names the env var holding the key replaced by the
// current one, e.g. MULTICA_LARK_SECRET_KEY_PREVIOUS.
const PreviousKeySuffix = "_PREVIOUS"

// LoadPreviousKey reads envVar+PreviousKeySuffix. Unset returns nil with
// no error; a set but invalid value is an error, so a typo cannot leave
// old ciphertext silently unreadable.
func LoadPreviousKey(envVar string) ([]byte, error) {
	name := envVar + PreviousKeySuffix
	if os.Getenv(name) == "" {
		return nil, nil
	}
	return LoadKey(name)
}
