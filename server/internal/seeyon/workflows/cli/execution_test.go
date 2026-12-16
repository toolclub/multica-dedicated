package workflowcli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestExecutionAcceptCarriesObservedRoundAndRevision(t *testing.T) {
	_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != apiBase+"/"+referenceID+"/execution/accept" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer mat_test" {
			t.Fatal("identity lost")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["version"] != float64(8) || body["round"] != float64(2) || body["issue_revision"] != float64(19) || body["node_id"] != "review" {
			t.Fatalf("wrong guards: %v", body)
		}
		fmt.Fprint(w, `{"state":"active","version":9}`)
	}, "", "execution", "accept", referenceID, "--version", "8", "--node", "review", "--round", "2", "--issue-revision", "19")
	if err != nil {
		t.Fatal(err)
	}
}

func TestExecutionReworkCarriesObservedDelivery(t *testing.T) {
	_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["round"] != float64(2) || body["dispatch_epoch"] != float64(3) || body["issue_revision"] != float64(19) {
			t.Fatalf("lost observation %v", body)
		}
		fmt.Fprint(w, `{"state":"active"}`)
	}, "", "execution", "rework", referenceID, "--version", "8", "--node", "work", "--reason", "More tests", "--round", "2", "--dispatch-epoch", "3", "--issue-revision", "19")
	if err != nil {
		t.Fatal(err)
	}
}

func TestExecutionRefusesUnobservedMutations(t *testing.T) {
	for _, args := range [][]string{
		{"confirm", referenceID}, {"accept", referenceID, "--version", "1", "--node", "review", "--round", "1"},
		{"rework", referenceID, "--version", "1", "--node", "review"}, {"resume", referenceID},
	} {
		t.Run(args[0], func(t *testing.T) {
			_, err := run(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid intention reached server") }, "", append([]string{"execution"}, args...)...)
			if err == nil {
				t.Fatal("missing guard accepted")
			}
		})
	}
}

func TestExecutionConflictDoesNotBlindlyRetry(t *testing.T) {
	calls := 0
	_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(409)
		fmt.Fprint(w, `{"error":"workflow_plan_changed"}`)
	}, "", "execution", "reconcile", referenceID)
	if err == nil || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestExecutionTakeoverAndRetryCarryObservedVersion(t *testing.T) {
	for _, action := range []string{"takeover", "retry"} {
		t.Run(action, func(t *testing.T) {
			_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != apiBase+"/"+referenceID+"/execution/"+action {
					t.Fatal(r.URL.Path)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if body["version"] != float64(7) || body["node_id"] != "work" {
					t.Fatal(body)
				}
				fmt.Fprint(w, `{"state":"active","version":8}`)
			}, "", "execution", action, referenceID, "--version", "7", "--node", "work")
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExecutionReconcileRecoveryVersionIsOptionalAndExplicit(t *testing.T) {
	for _, withVersion := range []bool{false, true} {
		t.Run(fmt.Sprint(withVersion), func(t *testing.T) {
			args := []string{"execution", "reconcile", referenceID}
			if withVersion {
				args = append(args, "--version", "7")
			}
			_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				version, present := body["version"]
				if present != withVersion || withVersion && version != float64(7) {
					t.Fatalf("body=%v withVersion=%t", body, withVersion)
				}
				fmt.Fprint(w, `{"state":"active","version":8}`)
			}, "", args...)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, version := range []string{"0", "-1"} {
		t.Run("invalid-"+version, func(t *testing.T) {
			_, err := run(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid recovery reached server") }, "", "execution", "reconcile", referenceID, "--version", version)
			if err == nil {
				t.Fatal("invalid explicit version accepted")
			}
		})
	}
}

func TestConversationConfirmationCarriesServerBoundEvidence(t *testing.T) {
	_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != apiBase+"/"+referenceID+"/execution/confirm-message" {
			t.Fatal(r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["plan_hash"] != "current-plan" || body["message_id"] != referenceID {
			t.Fatal(body)
		}
		fmt.Fprint(w, `{"state":"active"}`)
	}, "", "execution", "confirm-message", referenceID, "--plan-hash", "current-plan", "--message-id", referenceID)
	if err != nil {
		t.Fatal(err)
	}
}

func TestExecutionReconcileCarriesExplicitStopAttestations(t *testing.T) {
	_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Version int64 `json:"version"`
			Stops   []struct {
				TaskID       string `json:"task_id"`
				DispatchedAt string `json:"dispatched_at"`
			} `json:"confirmed_stops"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if r.URL.Path != apiBase+"/"+referenceID+"/execution/reconcile" || body.Version != 0 || len(body.Stops) != 2 {
			t.Fatalf("unexpected stop recovery: %s %+v", r.URL.Path, body)
		}
		if body.Stops[0].TaskID != referenceID || body.Stops[0].DispatchedAt != "2026-11-12T12:34:56.123456Z" || body.Stops[1].DispatchedAt != "2026-11-12T12:35:56.654321Z" {
			t.Fatalf("dispatch precision/identity lost: %+v", body.Stops)
		}
		fmt.Fprint(w, `{"state":"active"}`)
	}, "", "execution", "reconcile", referenceID, "--confirmed-stop", referenceID+"@2026-11-12T20:34:56.123456+08:00", "--confirmed-stop", referenceID+"@2026-11-12T12:35:56.654321Z")
	if err != nil {
		t.Fatal(err)
	}
}

func TestExecutionStopAttestationInputStaysLocal(t *testing.T) {
	for _, value := range []string{"", "not-a-task@2026-11-12T00:00:00Z", referenceID, referenceID + "@yesterday", referenceID + "@2026-11-12T00:00:00"} {
		t.Run(value, func(t *testing.T) {
			_, err := run(t, func(http.ResponseWriter, *http.Request) { t.Fatal("malformed stop attestation reached server") }, "", "execution", "reconcile", referenceID, "--confirmed-stop", value)
			if err == nil {
				t.Fatal("malformed CLI input accepted")
			}
		})
	}
}

func TestExecutionConfirmAuthorizationIsExplicit(t *testing.T) {
	for _, authorize := range []bool{false, true} {
		args := []string{"execution", "confirm", referenceID, "--plan-hash", "current-plan"}
		if authorize {
			args = append(args, "--authorize-execution")
		}
		_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			value, present := body["authorize_execution"]
			if present != authorize || authorize && value != true || body["plan_hash"] != "current-plan" {
				t.Fatalf("implicit/missing authority transfer: %v", body)
			}
			fmt.Fprint(w, `{"state":"active"}`)
		}, "", args...)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestExecutionAmendmentKeepsObservedAttempt(t *testing.T) {
	args := []string{"execution", "rework", referenceID, "--version", "7", "--node", "work", "--reason", "Test disabled departments", "--amendment"}
	_, err := run(t, func(http.ResponseWriter, *http.Request) { t.Error("unpinned amendment submitted") }, "", args...)
	if err == nil {
		t.Fatal("missing original turn")
	}
	args = append(args, "--round", "2", "--dispatch-epoch", "3", "--issue-revision", "9")
	_, err = run(t, func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request["amendment"] != true || request["round"] != float64(2) || request["dispatch_epoch"] != float64(3) || request["issue_revision"] != float64(9) {
			t.Errorf("lost amendment intent: %v %v", request, err)
		}
		fmt.Fprint(w, `{"state":"active"}`)
	}, "", args...)
	if err != nil {
		t.Fatal(err)
	}
}

func TestExecutionReadbackBoundsParallelReviewsAndPreservesReceipts(t *testing.T) {
	const head = "abcde12345abcde12345abcde12345abcde12345"
	note := strings.Repeat("测试", 1000)
	type object = map[string]any
	var nodes, facts []object
	for i := range 14 {
		key := fmt.Sprintf("review-%d", i)
		issue := fmt.Sprintf("issue-%d", i)
		node := object{"node_id": key, "issue_id": issue, "round": 3, "dispatch_epoch": 9, "state": "accepted"}
		if i < 10 {
			node["acceptance_evidence"] = object{"note": note, "merge_requests": []object{{"url": "https://example.test/repo/merge_requests/157", "head_sha": head}}}
		}
		if i == 1 {
			node["rework_requests"] = []string{note}
			node["rework_deliveries"] = []object{{"reason": note, "status": "delivered"}}
		}
		nodes = append(nodes, node)
		facts = append(facts, object{"id": issue, "revision": 9007199254740993})
	}
	payload, _ := json.Marshal(object{"nodes": nodes, "issue_facts": facts, "state": "active", "version": 8, "blocker": "waiting"})
	reply := func(w http.ResponseWriter, r *http.Request) { w.Write(payload) }
	for _, args := range [][]string{{"execution", "get", referenceID, "--output", "json"}, {"execution", "rework", referenceID, "--version", "7", "--node", "review-1", "--reason", "Revise tests"}} {
		out, err := run(t, reply, "", args...)
		if err != nil || len(out) > 6500 || strings.Contains(out, note) || !strings.Contains(out, head) || !strings.Contains(out, "review-13") || !strings.Contains(out, "delivered") || !strings.Contains(out, "9007199254740993") || !strings.Contains(out, "waiting") {
			t.Fatalf("compact result bytes=%d err=%v", len(out), err)
		}
		t.Logf("14-node readback bytes=%d vs raw=%d", len(out), len(payload))
	}
	full, err := run(t, reply, "", "execution", "get", referenceID, "--full")
	if err != nil || strings.Count(full, note) != 12 {
		t.Fatalf("lost complete result: %v", err)
	}
	single, err := run(t, reply, "", "execution", "get", referenceID, "--node", "review-1")
	if err != nil || strings.Count(single, note) != 3 || strings.Contains(single, "issue-2") || !strings.Contains(single, head) {
		t.Fatalf("incorrect focused result: %v", err)
	}
}

func TestExecutionNodeOnlyReworkNeverExpandsOnOlderServer(t *testing.T) {
	for _, supported := range []bool{true, false} {
		t.Run(fmt.Sprint(supported), func(t *testing.T) {
			wrote := false
			_, err := run(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" && r.URL.Path == "/api/seeyon/workflows/config" {
					fmt.Fprintf(w, `{"enabled":true,"supports_node_only_rework":%t}`, supported)
					return
				}
				if !supported || r.Method != "POST" || r.URL.Path != apiBase+"/"+referenceID+"/execution/rework" {
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					return
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["node_only"] != true {
					t.Errorf("lost node-only intention: %v, %v", body, err)
				}
				wrote = true
				fmt.Fprint(w, `{"state":"active"}`)
			}, "", "execution", "rework", referenceID, "--version", "8", "--node", "work", "--reason", "Correct this delivery", "--node-only")
			if wrote != supported || (err == nil) != supported {
				t.Fatalf("wrote=%t supported=%t err=%v", wrote, supported, err)
			}
		})
	}
}
