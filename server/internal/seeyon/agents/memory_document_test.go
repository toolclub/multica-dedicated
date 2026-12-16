package agents

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
)

func TestMemoryDocumentPreservesOriginalWhitespace(t *testing.T) {
	scope := memoryScope{Kind: "agent", ID: NewID()}
	content := "\n    indented code\r\n\r\nParagraph with a Markdown hard break.  \n"
	memory, err := validateMemory(memoryInput{Kind: "experience", Title: "Document", Content: content}, scope)
	if err != nil {
		t.Fatal(err)
	}
	if memory.Content != content {
		t.Fatalf("original document was changed: %q", memory.Content)
	}
	trimmed := memory
	trimmed.Content = strings.TrimSpace(content)
	if memoryChecksum(trimmed) == memoryChecksum(memory) {
		t.Fatal("content checksum ignored document whitespace")
	}
}

func TestMemoryDocumentRejectsBlankAndCountsOriginalBytes(t *testing.T) {
	scope := memoryScope{Kind: "agent", ID: NewID()}
	for _, content := range []string{"", " \t\n\r", "\u3000\n", "x" + strings.Repeat(" ", agentmemory.MaxContentBytes)} {
		if _, err := validateMemory(memoryInput{Kind: "experience", Title: "Document", Content: content}, scope); err == nil {
			t.Fatalf("accepted blank or oversized original body (%d bytes)", len(content))
		}
	}
	content := "x" + strings.Repeat(" ", agentmemory.MaxContentBytes-1)
	memory, err := validateMemory(memoryInput{Kind: "experience", Title: "Document", Content: content}, scope)
	if err != nil || memory.Content != content {
		t.Fatalf("exact byte limit should preserve original body: %v", err)
	}
}
