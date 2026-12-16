package agents

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestMemoryCreateRequestRetry(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	fx.User(t, "Memory owner", "memory-"+NewID()+"@example.test", testutil.Cols{"id": fx.UserID})
	fx.Member(t, fx.WorkspaceID, fx.UserID, "member")
	runtime := fx.Runtime(t, "Memory runtime")
	agent := fx.Agent(t, "Memory agent", runtime)
	otherAgent := fx.Agent(t, "Another memory agent", runtime)
	actor := Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}
	host := &fakeHost{actor: actor}
	service := &Service{Store: store, Host: host}
	input := memoryInput{AgentID: agent, RequestID: NewID(), Kind: "experience", Title: "Build notes", Content: "Original body.\n"}

	// Simulate a retry that reaches the handler while the original response may be lost.
	router := service.Router()
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan *httptest.ResponseRecorder, 2)
	for i := 0; i < 2; i++ {
		go func() {
			res := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/memory", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(res, req)
			done <- res
		}()
	}
	var first, retry Memory
	for _, memory := range []*Memory{&first, &retry} {
		res := <-done
		if res.Code != http.StatusCreated {
			t.Fatalf("create/replay status = %d, want 201: %s", res.Code, res.Body)
		}
		if err := json.Unmarshal(res.Body.Bytes(), memory); err != nil {
			t.Fatal(err)
		}
	}
	if first.ID == "" || first.ID != retry.ID || first.Checksum != retry.Checksum {
		t.Fatalf("retry created different records: %q and %q", first.ID, retry.ID)
	}
	var list memoryList
	memoryCall(t, service, "GET", "/memory?agent_id="+agent, nil, 200, &list)
	if len(list.Items) != 1 || list.Items[0].ID != first.ID {
		t.Fatalf("expected a single created record, got %+v", list.Items)
	}
	var events struct{ Items []memoryEvent }
	memoryCall(t, service, "GET", "/memory/events?agent_id="+agent, nil, 200, &events)
	if len(events.Items) != 1 || events.Items[0].Action != "created" {
		t.Fatalf("expected one audit event, got %+v", events.Items)
	}

	var problemResponse struct{ Code string }
	changed := input
	changed.Content = "Changed request."
	memoryCall(t, service, "POST", "/memory", changed, 409, &problemResponse)
	if problemResponse.Code != "memory_request_conflict" {
		t.Fatalf("changed request code = %q", problemResponse.Code)
	}
	changed.AgentID = otherAgent
	memoryCall(t, service, "POST", "/memory", changed, 201, &retry)
	if retry.ID == first.ID {
		t.Fatal("request key was not scoped to the target agent")
	}
	host.actor.UserID = NewID()
	memoryCall(t, service, "POST", "/memory", input, 404, nil)
	host.actor = actor

	memoryCall(t, service, "PATCH", "/memory/"+first.ID, map[string]string{"checksum": first.Checksum, "content": "Edited body."}, 200, &retry)
	memoryCall(t, service, "POST", "/memory", input, 201, &retry)
	if retry.ID != first.ID || retry.Content != "Edited body." {
		t.Fatalf("retry overwrote the edited record: %+v", retry)
	}
	memoryCall(t, service, "DELETE", "/memory/"+first.ID, map[string]string{"checksum": retry.Checksum}, 200, nil)
	memoryCall(t, service, "POST", "/memory", input, 409, &problemResponse)
	if problemResponse.Code != "memory_import_removed" {
		t.Fatalf("deleted result code = %q", problemResponse.Code)
	}
	memoryCall(t, service, "GET", "/memory?agent_id="+agent, nil, 200, &list)
	if len(list.Items) != 0 {
		t.Fatal("retry resurrected a removed record")
	}
}
