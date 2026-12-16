// Package promptcontext bounds repeated context on verified native session resumes.
package promptcontext

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
)

type Scope struct{ Workspace, Agent, Runtime, Issue, Chat, Session string }
type snapshot map[string][32]byte
type readers struct {
	count      int
	overlapped bool
}
type Ledger struct {
	mu     sync.Mutex
	saved  map[Scope]snapshot
	active map[Scope]readers
}
type Turn struct {
	prior, current snapshot
	Bytes          map[string]int
	// ResetRunContext means a native session is reachable but its previous
	// inventory is unknown, so omissions cannot be reported as individual removals.
	ResetRunContext bool
}

// NewFullTurn measures a complete prompt for an adapter whose native session
// continuity cannot be verified. It owns no ledger entry or delivery receipt.
func NewFullTurn() *Turn {
	return &Turn{Bytes: make(map[string]int)}
}

// Begin consumes the snapshot. An interrupted turn may already have changed
// the transcript, so the previous snapshot cannot safely serve another turn.
func (l *Ledger) Begin(key Scope, resume bool) *Turn {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.saved == nil {
		l.saved = make(map[Scope]snapshot)
		l.active = make(map[Scope]readers)
	}
	t := &Turn{current: make(snapshot), Bytes: make(map[string]int)}
	if key.Session == "" {
		return t
	}
	if resume {
		t.prior = l.saved[key]
	}
	t.ResetRunContext = t.prior == nil
	delete(l.saved, key)
	r := l.active[key]
	r.count++
	if r.count > 1 {
		r.overlapped = true
	}
	l.active[key] = r
	return t
}

// FileRevision compares the exact file bytes across successfully delivered
// turns. The short revision is for the model; comparisons use the entire hash.
func (t *Turn) FileRevision(key, content string) (revision string, changed bool) {
	if content == "" {
		if t != nil && t.current != nil {
			_, changed = t.prior[key]
		}
		return "", changed
	}
	sum := sha256.Sum256([]byte(content))
	if t != nil && t.current != nil {
		t.current[key] = sum
		old, ok := t.prior[key]
		changed = t.prior != nil && (!ok || old != sum)
	}
	return hex.EncodeToString(sum[:8]), changed
}

func (t *Turn) Block(key, body string, dependencies ...string) string {
	return t.BlockWithReminder(key, body, "", dependencies...)
}

// BlockWithReminder keeps an available recovery pointer for context that must
// remain reconstructible after the native harness compacts its transcript.
func (t *Turn) BlockWithReminder(key, body, reminder string, dependencies ...string) string {
	if t == nil {
		return body
	}
	if t.current == nil {
		t.Bytes[key] = len(body)
		return body
	}
	if body != "" {
		h := sha256.New()
		for _, part := range append(dependencies, body) {
			// Hash separately to preserve boundaries even for binary input.
			digest := sha256.Sum256([]byte(part))
			h.Write(digest[:])
		}
		var sum [32]byte
		h.Sum(sum[:0])
		t.current[key] = sum
		if old, ok := t.prior[key]; ok && old == sum {
			body = reminder
		}
	} else if _, ok := t.prior[key]; ok {
		body = "\nPrevious " + key + " context no longer applies.\n"
	}
	t.Bytes[key] = len(body)
	return body
}

func (l *Ledger) Finish(start Scope, session string, completed bool, t *Turn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.active[start]
	if r.count > 1 {
		r.count--
		l.active[start] = r
	} else {
		delete(l.active, start)
	}
	if !completed || r.overlapped || session == "" {
		return
	}
	dest := start
	dest.Session = session
	if l.active[dest].count != 0 {
		return
	}
	// Eviction costs one full turn. Store fingerprints only.
	if len(l.saved) >= 1024 {
		for key := range l.saved {
			delete(l.saved, key)
			break
		}
	}
	l.saved[dest] = t.current
}
