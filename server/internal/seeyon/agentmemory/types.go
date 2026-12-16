// Package agentmemory defines the portable, task-scoped memory delivery contract.
package agentmemory

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
)

const PrivateTaskFilesCapability = "seeyon-private-task-memory-v1"
const IndexedExperiencesCapability = "seeyon-indexed-experiences-v1"

const Format = "multica.agent-memory/v1"
const MaxEntries = 232

// Older upload clients and servers use this fallback when no result budget was negotiated.
const LegacyArchiveResultLimit = 100
const MaxPrivateLibraryEntries = 1024

// Published entries and private entries are independently scoped.
const MaxPublicLibraryEntries = 1024
const PreviousPortableEntries = 1124
const MaxPortableEntries = MaxIndexedTaskEntries
const ExpandedPortableLibraryCapability = "seeyon-expanded-portable-library-v1"
const PreviousIndexedEntries = MaxPrivateLibraryEntries + MaxEntries
const LargeMemoryLibraryCapability = "seeyon-large-memory-library-v1"
const MaxContentBytes = 32 * 1024
const MaxBundleBytes = 8 * 1024 * 1024

// The workspace reader checks at most 2048 manifest files, including index.md.
const MaxIndexedTaskEntries = 2047
const maxIndexedTaskBytes = 16 * 1024 * 1024

// Inline budgets keep cold-start prompt footprint bounded while overflowing
// rules stay mandatory via RequiredRead file pointers and experiences stay in index.md.
const MaxRuleInlineBytes = 32 * 1024
const DefaultInlineRuleBytes = 8 * 1024
const DefaultInlineExperienceBytes = 6 * 1024
const DefaultInlineExperienceCount = 8

// PriorEntry records the minimal metadata of an entry delivered on a previous
// completed turn of the same provider session, used to compute resumed-turn deltas.
type PriorEntry struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	Title           string `json:"title"`
	Checksum        string `json:"checksum"`
	SummaryChecksum string `json:"summary_checksum,omitempty"`
	Selected        bool   `json:"selected"`
	RequiredRead    bool   `json:"required_read,omitempty"`
}

// PriorDelivery summarizes the memory snapshot delivered in the previous turn
// of the resumed provider session so the daemon can skip repeating unchanged rules.
type PriorDelivery struct {
	ContentChecksum string       `json:"content_checksum"`
	Entries         []PriorEntry `json:"entries,omitempty"`
}

// EntrySummaryChecksum returns the stable SHA-256 digest of an entry's summary
// text. It is computed from Summary on the fly and never serialized onto Entry
// so Bundle.Checksum / ContentChecksum remain byte-identical for older clients.
func EntrySummaryChecksum(e Entry) string {
	if e.Summary != "" {
		return Digest(e.Summary)
	}
	return ""
}

// BuildPriorDelivery extracts compact metadata from a previously delivered bundle.
func BuildPriorDelivery(b Bundle) *PriorDelivery {
	checksum := b.ContentChecksum
	if checksum == "" {
		checksum = b.StableContentChecksum()
	}
	if checksum == "" {
		return nil
	}
	entries := make([]PriorEntry, 0, len(b.Entries))
	for _, e := range b.Entries {
		entries = append(entries, PriorEntry{
			ID:              e.ID,
			Kind:            e.Kind,
			Title:           e.Title,
			Checksum:        e.Checksum,
			SummaryChecksum: EntrySummaryChecksum(e),
			Selected:        e.Selected,
			RequiredRead:    e.RequiredRead,
		})
	}
	return &PriorDelivery{ContentChecksum: checksum, Entries: entries}
}

// Entry is authorized by the server before being included in a task snapshot.
type Entry struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	Summary      string `json:"summary"`
	Content      string `json:"content"`
	LoadMode     string `json:"load_mode"`
	Scope        string `json:"scope"`
	Selected     bool   `json:"selected"`
	RequiredRead bool   `json:"required_read,omitempty"`
	Checksum     string `json:"checksum"`
}

type Bundle struct {
	CapturedAt         string  `json:"captured_at"`
	Format             string  `json:"format"`
	AgentID            string  `json:"agent_id"`
	TaskID             string  `json:"task_id"`
	WorkspaceID        string  `json:"workspace_id"`
	Root               string  `json:"root,omitempty"`
	Entries            []Entry `json:"entries"`
	Checksum           string  `json:"checksum"`
	ContentChecksum    string  `json:"content_checksum,omitempty"`
	Installation       bool    `json:"installation,omitempty"`
	IndexedExperiences bool    `json:"indexed_experiences,omitempty"`
}

func (b Bundle) ByteLimit() int {
	if b.IndexedExperiences {
		return maxIndexedTaskBytes
	}
	return MaxBundleBytes
}

func entryLimit(indexed bool) int {
	if indexed {
		return MaxIndexedTaskEntries
	}
	return MaxEntries
}

func (b *Bundle) HasPrivateEntries() bool {
	if b != nil {
		for _, entry := range b.Entries {
			if entry.Scope == "agent" {
				return true
			}
		}
	}
	return false
}

// Digest hashes exact UTF-8 content bytes; it is also used for exported files.
func Digest(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// StableContentChecksum identifies guidance independently of a task, time or directory.
func (b Bundle) StableContentChecksum() string {
	entries := append([]Entry(nil), b.Entries...)
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	raw, _ := json.Marshal(struct {
		Format             string
		AgentID            string
		WorkspaceID        string
		Entries            []Entry
		IndexedExperiences bool `json:",omitempty"`
	}{b.Format, b.AgentID, b.WorkspaceID, entries, b.IndexedExperiences})
	return Digest(string(raw))
}

// Seal fixes the wire digest including task identity, and a separate content digest.
func (b *Bundle) Seal() {
	b.Checksum = ""
	b.ContentChecksum = b.StableContentChecksum()
	raw, _ := json.Marshal(b)
	b.Checksum = Digest(string(raw))
}

func (b Bundle) ValidDigest() bool {
	expected := b.Checksum
	b.Checksum = ""
	raw, _ := json.Marshal(b)
	return expected != "" && expected == Digest(string(raw)) && (b.ContentChecksum == "" || b.ContentChecksum == b.StableContentChecksum())
}
