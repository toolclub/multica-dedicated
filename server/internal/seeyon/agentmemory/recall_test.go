package agentmemory

import (
	"strings"
	"testing"
)

func TestRecalledExperienceIsEvidenceAndLongBodiesStayFileBacked(t *testing.T) {
	b := memoryBundle()
	e := &b.Entries[1]
	e.LoadMode, e.Selected = "on_demand", true
	e.Content = "Records at this site use the local ordering. Other sites have separate settings."
	e.Checksum = Digest(e.Content)
	b.Seal()
	cold := Instructions(b, "/private/run")
	if !strings.Contains(cold, e.Content) || !strings.Contains(cold, recalledExperienceNotice) || !strings.Contains(cold, "/private/run/experiences/"+e.ID+".md") {
		t.Fatal("matched evidence and its task-local origin must be available without a tool call")
	}
	prior := BuildPriorDelivery(b)
	e.Content = strings.Repeat("historical reference ", 150)
	e.Checksum = Digest(e.Content)
	b.Seal()
	delta := ResumedInstructions(b, "/private/next", prior)
	if strings.Contains(delta, "historical reference") || !strings.Contains(delta, "Read the complete entry") || !strings.Contains(delta, "/private/next/experiences/"+e.ID+".md") {
		t.Fatal("long experience was clipped, inlined, or referenced through a stale task")
	}
	prior = BuildPriorDelivery(b)
	e.Selected = false
	b.Seal()
	delta = ResumedInstructions(b, "/private/final", prior)
	if strings.Contains(delta, e.Content) || !strings.Contains(delta, "do NOT follow these anymore") {
		t.Fatal("prior suggestion stayed active after the topic changed")
	}
}

func TestRelatedUploadPointsToCurrentTaskAfterResumeWithoutInlining(t *testing.T) {
	b := memoryBundle()
	e := &b.Entries[1]
	e.Selected = false
	e.Scope = "agent"
	e.Kind = "experience"
	e.LoadMode = "on_demand"
	e.Summary = RelatedUploadPrefix + "Measured inventory"
	e.Content = "A private source fact kept out of the prompt."
	e.Checksum = Digest(e.Content)
	b.Seal()
	previous := b
	previous.Entries = append([]Entry(nil), b.Entries...)
	previous.Entries[1].Selected = true
	previous.Entries[1].Summary = UploadedExperiencePrefix + "Measured inventory"
	previous.Seal()
	delta := ResumedInstructions(b, "/task/here", BuildPriorDelivery(previous))
	if strings.Contains(delta, "do NOT follow these anymore") || !strings.Contains(delta, "reopen its current file") {
		t.Fatal("still-authorized source pointer was misreported as revoked")
	}
	for _, text := range []string{Instructions(b, "/task/here"), ResumedInstructions(b, "/task/here", BuildPriorDelivery(b))} {
		if strings.Contains(text, e.Content) || !strings.Contains(text, "/task/here/experiences/"+e.ID+".md") || !strings.Contains(text, "Measured inventory") {
			t.Fatal("related source was not a current-task file pointer")
		}
	}
}
