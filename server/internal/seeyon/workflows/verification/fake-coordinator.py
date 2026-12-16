#!/usr/bin/env python3
"""Controlled local fixture; uses the real task-scoped CLI, never a model."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import urllib.error
import urllib.request

root = Path("/fixture")
if not (root / ".controlled-workflow-confirmation").is_file():
    raise SystemExit("Not a controlled workflow fixture")
if "--version" in sys.argv:
    print("2.1.101 (Claude Code)")
    raise SystemExit(0)
if sys.argv[1:3] == ["auth", "status"]:
    print(json.dumps({"loggedIn": True, "authMethod": "api_key"}))
    raise SystemExit(0)
task = os.environ.get("MULTICA_TASK_ID")
if not task:
    raise SystemExit(0)
if os.environ.get("MULTICA_SERVER_URL", "").rstrip("/") != "http://backend:8080":
    raise SystemExit("Only the isolated backend service is allowed")
prompt = sys.stdin.readline()
if not prompt:
    raise SystemExit(0)
mode_file = root / "scenario.json"
mode = json.loads(mode_file.read_text()) if mode_file.exists() else {}


def trace(action, **fields):
    with (root / "trace.jsonl").open("a") as output:
        output.write(json.dumps({"task_id": task, "action": action, **fields}) + "\n")


def cli(*args, body=None):
    response = subprocess.run(["/app/multica", *args], input=body, text=True,
                              capture_output=True, timeout=30)
    if response.returncode:
        raise RuntimeError("Fixture CLI request failed: " + response.stderr[:300])
    return json.loads(response.stdout) if response.stdout.strip() else None


print(json.dumps({"type": "system", "subtype": "init", "session_id": "fixture-" + task}), flush=True)
output = "Controlled fixture response; no model was called."
try:
    agent = os.environ.get("MULTICA_AGENT_ID")
    if agent == mode.get("coordinator_id") and mode.get("reference_id"):
        reference = mode["reference_id"]
        doc = cli("workflow", "get", reference)
        marker = root / ("prepared-" + reference)
        if mode.get("prepare") and not marker.exists():
            graph = doc["graph"]
            graph["description"] = "Deliver this controlled confirmation scenario; preserve all edited nodes."
            for _ in range(2):
                doc = cli("workflow", "update", reference, "--version", str(doc["version"]),
                          "--file", "-", "--apply", body=json.dumps(graph))
            # Task credentials must remain unable to approve their own plan.
            status = cli("workflow", "execution", "get", reference)
            request = urllib.request.Request(
                "http://backend:8080/api/seeyon/workflows/references/" + reference + "/execution/confirm",
                data=json.dumps({"plan_hash": status["plan_hash"]}).encode(),
                headers={"Authorization": "Bearer " + os.environ["MULTICA_TOKEN"],
                         "X-Workspace-ID": os.environ["MULTICA_WORKSPACE_ID"], "Content-Type": "application/json"},
                method="POST")
            try:
                urllib.request.build_opener(urllib.request.ProxyHandler({})).open(request, timeout=10)
                raise RuntimeError("Machine unexpectedly confirmed its own plan")
            except urllib.error.HTTPError as error:
                if error.code != 403:
                    raise
                trace("machine_confirmation_refused", status=error.code)
            marker.touch()
            trace("plan_applied_during_run", revision=doc["active_revision"], ready_while_running=doc.get("proposal_ready"))
        evidence = cli("workflow", "execution", "get", reference).get("conversation_confirmation")
        if evidence and mode.get("semantic_approval"):
            state = cli("workflow", "execution", "confirm-message", reference,
                        "--plan-hash", evidence["plan_hash"], "--message-id", evidence["message_id"])
            trace("human_message_confirmed", message_id=evidence["message_id"], state=state["state"])
        if mode.get("diagram"):
            edges = [e for e in doc["graph"]["edges"] if e["kind"] == "dependency"]
            diagram = "\n".join(e["source"] + " --> " + e["target"] for e in edges)
            output = "Review the current applied plan, then confirm.\n```mermaid\nflowchart LR\n" + diagram + "\n```"
    elif agent == mode.get("worker_id"):
        match = re.search(r"Your assigned issue ID is:\s*([0-9a-f-]{36})", prompt)
        if not match:
            raise RuntimeError("Fixture worker has no assigned Issue")
        issue = cli("issue", "get", match[1], "--output", "json")
        if issue.get("status") == "done" and mode.get("supplemental"):
            artifact = Path.cwd() / "supplemental-delivery.md"
            artifact.write_text("Supplemental implementation evidence for the accepted design.\n")
            body = Path.cwd() / "supplemental-reply.md"
            body.write_text("Supplemental implementation delivered; preserve the accepted baseline. Added mobile validation evidence.")
            parent = re.search(r"--parent\s+([0-9a-f-]{36})", prompt)
            if not parent:
                raise RuntimeError("Supplemental fixture has no triggering comment")
            cli("issue", "comment", "add", match[1], "--parent", parent[1], "--content-file", str(body), "--output", "json")
            trace("supplement_delivered", issue_id=match[1], artifact=str(artifact))
            output = "Supplemental implementation delivered without reopening the accepted node."
        else:
            cli("issue", "update", match[1], "--status", "in_review", "--output", "json")
            trace("worker_delivered", issue_id=match[1])
            output = "Controlled worker delivery ready for review."
    trace("completed")
    print(json.dumps({"type": "result", "subtype": "success", "is_error": False,
                      "result": output, "session_id": "fixture-" + task,
                      "usage": {"input_tokens": 0, "output_tokens": 0}}), flush=True)
except Exception as error:
    trace("fixture_error", message=str(error))
    print(json.dumps({"type": "result", "subtype": "error_during_execution", "is_error": True,
                      "result": str(error)}), flush=True)
    raise SystemExit(1)
