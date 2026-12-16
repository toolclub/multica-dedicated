package agents

import (
	"encoding/json"
	"sort"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
)

type uploadChange struct {
	m        Memory
	previous string
	anchor   uploadAnchor
	action   string
}

// This limit includes inactive managed content and citations. The existing
// (smaller) wire limit independently applies to the active projection.
func checkPrivateLibraryBudget(rows []Memory) error {
	if len(rows) > agentmemory.MaxPrivateLibraryEntries {
		return problem(400, "memory_library_limit_exceeded")
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	if len(data) > agentmemory.MaxBundleBytes {
		return problem(400, "memory_storage_budget_exceeded")
	}
	return checkMemoryWireBudget(rows)
}

// All freshly accepted uploads initially carry pending status. Allocate the active
// byte budget across source files before allocating a second entry to
// any one source. Existing entries are never demoted to make room.
func activateNewUploads(rows []Memory, writes []uploadChange, detailed bool, counts *uploadDeltaCounts) {
	positions := make(map[string]int, len(rows))
	sourceCount := map[string]int{}
	active, bytes := 0, 2 // enclosing JSON array
	for i, m := range rows {
		positions[m.ID] = i
		if m.Status != "active" {
			continue
		}
		b, _ := json.Marshal(memoryWireEntry(m))
		if active > 0 {
			bytes++
		}
		active++
		bytes += len(b)
		sourceCount[m.SourceFile+"\x00"+m.SourcePath]++
	}
	type candidate struct {
		index, round int
		source       string
	}
	var pending []candidate
	for i, w := range writes {
		if w.action != "created" {
			continue
		}
		source := w.m.SourceFile + "\x00" + w.m.SourcePath
		pending = append(pending, candidate{i, sourceCount[source], source})
		sourceCount[source]++
	}
	sort.SliceStable(pending, func(i, j int) bool {
		if pending[i].round != pending[j].round {
			return pending[i].round < pending[j].round
		}
		return pending[i].source < pending[j].source
	})
	remaining := len(pending)
	for _, c := range pending {
		w := &writes[c.index]
		raw, _ := json.Marshal(memoryWireEntry(w.m))
		cost := len(raw)
		if active > 0 {
			cost++
		}
		if bytes+cost > memoryScopeWireBudget {
			continue
		}
		w.m.Status = "active"
		w.m.Checksum = memoryChecksum(w.m)
		rows[positions[w.m.ID]] = w.m
		bytes += cost
		active++
		remaining--
	}
	if !detailed {
		counts.PendingActivation = remaining
		return
	}
	// Keep verified findings that exceeded the active wire byte budget available
	// to indexed tasks and explicit workspace sync.
	for i := range writes {
		w := &writes[i]
		if w.action == "created" && w.m.Status == "pending" {
			w.m.Status = "searchable"
			w.m.Checksum = memoryChecksum(w.m)
			rows[positions[w.m.ID]] = w.m
			counts.Searchable++
		}
	}
}
