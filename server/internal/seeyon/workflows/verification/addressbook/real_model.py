"""Run an opt-in three-role model test against an isolated local LDAP deployment."""

import hashlib
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path


HERE = Path(__file__).resolve().parent
ORIGIN = "http://localhost:23141"
BASE = "/api/seeyon/workflows/references"
FRONT = ("frontend.mjs", "frontend.test.mjs")
BACK = ("backend.mjs", "backend.test.mjs")
QA = ("qa.test.mjs", "qa.json")
CONTRACT = """Synthetic address-book acceptance. All files are plain Node ES modules. No npm packages or network data.
frontend.mjs exports buildSearch({department,includeChildren=false,query=''}) returning a URLSearchParams query string
WITHOUT a leading '?', containing department, includeChildren ('true' or 'false') and q (the query text), correctly URL encoded.
backend.mjs exports searchDirectory({department,includeChildren=false,query='',allowedDepartments},people,parents).
people are records {id,name,department,active:boolean}, parents is an object mapping child department ID to parent ID,
allowedDepartments is an array of department IDs. Return {status,ids}. Missing/empty root: 400 and [].
Unauthorized root: 403 and []. Otherwise 200, only active people in the root (by default) or authorized descendants
of any depth if includeChildren is true, only departments present in allowedDepartments, case-insensitive name
substring match, ids sorted lexicographically. No matches returns 200 and []."""


def checked(condition, message):
    if not condition:
        raise RuntimeError(message)


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


class Scenario:
    def __init__(self, path):
        self.manifest = json.loads(path.read_text())
        checked(self.manifest["slug"] == "v8-real-addressbook", "Expected an isolated real-model workspace")
        self.run_dir = path.parent / "real-addressbook-result"
        self.run_dir.mkdir(mode=0o700, exist_ok=True)
        self.client = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
        self.owner = self.manifest["reviewer"]["user_id"]
        self.headers = {
            "Content-Type": "application/json",
            "Authorization": "Bearer " + Path(self.manifest["reviewer"]["token_file"]).read_text().strip(),
            "X-Workspace-ID": self.manifest["workspace_id"],
        }
        self.stage_file = self.run_dir / "scenario.json"

    def api(self, path, method="GET", body=None, binary=False):
        checked(path.startswith("/") and not path.startswith("//"), "Unexpected fixture path")
        req = urllib.request.Request(ORIGIN + path, method=method, headers=self.headers,
                                     data=json.dumps(body).encode() if body is not None else None)
        try:
            with self.client.open(req, timeout=20) as resp:
                raw = resp.read(512001)
        except urllib.error.HTTPError as err:
            raise RuntimeError(f"{method} {path.split('?')[0]}: HTTP {err.code} {err.read(250).decode(errors='replace')}") from err
        checked(len(raw) <= 512000, "Oversized local test artifact or response")
        return raw if binary else json.loads(raw) if raw else {}

    def setup(self):
        if self.stage_file.exists():
            return json.loads(self.stage_file.read_text())
        roles = self.manifest["roles"]
        checked(len({v["runtime_id"] for v in roles.values()}) == 3, "Three separate runtimes required")
        project = self.api("/api/projects", "POST", {"title": "合成通讯录 · 模型协作验收"})
        parent = self.api("/api/issues", "POST", {
            "project_id": project["id"], "title": "通讯录范围与权限 · 三个真实模型执行机交付",
            "description": CONTRACT, "assignee_type": "member", "assignee_id": self.owner,
        })
        definitions = [
            ("scope", "明确部门搜索范围", None, "确认合成的契约后，两个独立执行机并行工作。"),
            ("frontend", "前端构造搜索参数", "frontend", "Implement ONLY frontend.mjs and frontend.test.mjs in the current directory. Use node:test to cover input encoding and defaults."),
            ("backend", "后端过滤部门与人员", "backend", "Implement ONLY backend.mjs and backend.test.mjs in the current directory. Use node:test to cover authorization, nested scope and inactive records."),
            ("front_review", "前端独立检视", None, "对从本次前端任务下载的源码独立验证，再放行。"),
            ("back_review", "后端独立检视", None, "对从本次后端任务下载的源码独立验证，再放行。"),
            ("qa", "跨执行机联调验收", "qa", """Find the two actual upstream source attachments frontend.mjs and backend.mjs from the accepted workflow handoff.
Download them using multica attachment download <id> --output-dir . (or inspect the upstream issues using the platform API).
Do not rewrite or generate the upstream modules. Create qa.test.mjs importing './frontend.mjs' and './backend.mjs';
use node:test and real assertions to combine the decoded frontend query with backend calls for default scope, descendants,
forbidden department and inactive contacts. Run node --test qa.test.mjs. Create qa.json containing frontendSha256 and
backendSha256 of the EXACT downloaded bytes, plus passed (the actual number of passing tests). Attach qa.test.mjs and qa.json."""),
            ("release", "人工核实最终交付", None, "核对 QA 报告、上下游 SHA 和重新执行的测试再验收。"),
        ]
        nodes = []
        for idx, (key, title, role, brief) in enumerate(definitions):
            detail = brief
            if role:
                files = FRONT if role == "frontend" else BACK if role == "backend" else QA
                detail += "\n" + CONTRACT + "\nUse real shell/tools now. Work only in this isolated task directory. "
                detail += "Run your tests. Then run multica issue update <THIS current task's Issue ID> --status in_review "
                detail += " ".join("--attachment " + name for name in files)
                detail += ". Use the Issue ID/identifier in your task context. Never accept the node yourself. Stop after submission."
            nodes.append({"id": key, "title": title, "description": detail, "requires_confirmation": True,
                          "deliverable": ", ".join(FRONT if role == "frontend" else BACK if role == "backend" else QA) if role else title,
                          "acceptance": "实际产物、断言与指定的源码版本可核对。" if role else brief,
                          "assignee": {"type":"agent","id":roles[role]["agent_id"]} if role else {"type":"member","id":self.owner},
                          "position":{"x":[0,300,300,600,600,900,1200][idx],"y":[140,0,280,0,280,140,140][idx]}})
        links=[("scope","frontend"),("scope","backend"),("frontend","front_review"),("backend","back_review"),
               ("front_review","qa"),("back_review","qa"),("qa","release")]
        graph={"nodes":nodes,"edges":[{"id":a+"-"+b,"source":a,"target":b,"kind":"dependency"} for a,b in links]}
        ref=self.api(BASE,"POST",{"name":"合成通讯录真实模型协作","issue_id":parent["id"],"project_id":project["id"],"graph":graph})
        self.api(BASE+"/"+ref["id"]+"/apply","POST",{"version":ref["version"]})
        setup={"reference":ref["id"],"parent":parent["id"],"project":project["id"]}
        self.stage_file.write_text(json.dumps(setup))
        return setup

    def files(self, issue, filenames):
        items = self.api("/api/issues/"+issue+"/attachments")
        result = {}
        for name in filenames:
            matches = [x for x in items if x["filename"] == name]
            checked(matches, f"Missing linked artifact {name} on {issue}")
            target = max(matches,key=lambda x:x.get("created_at",""))
            metadata=self.api("/api/attachments/"+target["id"])
            url=urllib.parse.urlsplit(metadata["download_url"])
            checked(url.hostname in {None,"localhost","127.0.0.1","frontend","backend"}, "External file host refused")
            raw=self.api(url.path+("?" + url.query if url.query else ""),binary=True)
            checked(bool(raw),f"{name} is empty")
            dest = self.run_dir/name; dest.write_bytes(raw);dest.chmod(0o644)
            result[name]={"id":target["id"],"sha256":hashlib.sha256(raw).hexdigest(),"bytes":len(raw)}
        return result

    def sandbox(self, command):
        args=["docker","run","--rm","--network","none","--read-only","--cap-drop","ALL","--security-opt","no-new-privileges",
              "--user","node","--pids-limit","64","--memory","192m","--cpus","1","--tmpfs","/tmp:rw,size=12m",
              "-v",str(self.run_dir)+":/checks:ro","-v",str(HERE/"check-real-inputs.mjs")+":/independent.mjs:ro",
              "-w","/checks","--entrypoint","node","multica-addressbook-1205-web:local",*command]
        p=subprocess.run(args,capture_output=True,text=True,timeout=45)
        checked(p.returncode==0,"Isolated verification failed: "+(p.stdout+p.stderr)[-1000:])
        return p.stdout

    def validate(self, role, node, artifacts):
        files = self.files(node["issue_id"],{"frontend":FRONT,"backend":BACK,"qa":QA}[role])
        # Expose only the artifact directory to a disposable, unprivileged verifier.
        self.run_dir.chmod(0o755)
        try:
            mode="combined" if role=="qa" else role
            independent=json.loads(self.sandbox(["/independent.mjs","/checks",mode]).strip().splitlines()[-1])
            checked(independent["ok"] and independent["failed"]==0,"Independent contract failed")
            suite=QA[0] if role=="qa" else role+".test.mjs"
            tap=self.sandbox(["--test","--test-reporter=tap",suite])
            checked("# fail 0" in tap and "# pass 0\n" not in tap,"The model's suite did not run passing assertions")
            if role=="qa":
                report=json.loads((self.run_dir/"qa.json").read_text())
                checked(report.get("passed",0)>=4,"Incomplete QA checks")
                for source in ["frontend","backend"]:
                    checked(report[source+"Sha256"] == artifacts[source]["files"][source+".mjs"]["sha256"],"QA input hash mismatch: "+source)
                checked(f"# pass {report['passed']}\n" in tap,"QA report count differs from real test output")
            return {"files":files,"independent":independent,"model_suite":tap[-550:]}
        finally:
            self.run_dir.chmod(0o700)

    def run(self):
        setup=self.setup(); endpoint=BASE+"/"+setup["reference"]+"/execution"
        state=self.api(endpoint)
        if state["state"]=="unconfirmed": self.api(endpoint+"/confirm","POST",{"plan_hash":state["plan_hash"]})
        print("Local model workflow",ORIGIN+"/"+self.manifest["slug"]+"/issues/"+setup["parent"],flush=True)
        proof_path=self.run_dir/"proof.json"; proof=json.loads(proof_path.read_text()) if proof_path.exists() else {"stages":{}}
        end=time.monotonic()+1800; last=""
        while time.monotonic()<end:
            state=self.api(endpoint); nodes={n["node_id"]:n for n in state["nodes"]}
            statuses=" ".join(k+"="+v["state"] for k,v in nodes.items())
            if statuses!=last:print(statuses,flush=True);last=statuses
            if state["state"]=="completed":
                checked(len(nodes)==7 and all(n["state"]=="accepted" for n in nodes.values()),"Incomplete graph")
                checked(set(proof["stages"])=={"frontend","backend","qa"},"Missing independent model proofs")
                proof.update(setup,workspace=self.manifest["workspace_id"],state="completed",nodes={k:[n["issue_id"],n["round"],n["state"]] for k,n in nodes.items()})
                proof_path.write_text(json.dumps(proof,ensure_ascii=False,indent=2));return
            for key,n in nodes.items():
                if "accept" not in (n.get("allowed_actions") or []):continue
                payload={"version":state["version"],"node_id":key,"round":n["round"],"dispatch_epoch":n["dispatch_epoch"]}
                fact=next((f for f in state["issue_facts"] if f["id"]==n["issue_id"]),None)
                if not fact:continue
                payload["issue_revision"]=fact["revision"]
                if key in {"frontend","backend","qa"}:
                    history=self.api("/api/issues/"+n["issue_id"]+"/task-runs")
                    runs=[x for x in history if x["id"]==n["run_id"] and x["status"]=="completed"]
                    if not runs:continue
                    role=self.manifest["roles"][key]
                    checked(runs[0]["runtime_id"]==role["runtime_id"] and runs[0]["agent_id"]==role["agent_id"],"Wrong agent or runtime")
                    output=self.validate(key,n,proof["stages"])
                    output.update(runtime_id=role["runtime_id"],agent_id=role["agent_id"],run_id=n["run_id"],issue_id=n["issue_id"])
                    proof["stages"][key]=output
                    payload["acceptance_evidence"]={"note":"独立隔离复跑通过，共 "+str(output["independent"]["passed"])+" 项契约检查。","attachments":[{"id":f["id"]} for f in output["files"].values()]}
                self.api(endpoint+"/accept","POST",payload)
                proof_path.write_text(json.dumps(proof,ensure_ascii=False,indent=2))
                break
            time.sleep(2)
        raise RuntimeError("Timed out waiting for actual model deliveries; inspect the linked local tasks")


if __name__=="__main__":
    checked(os.environ.get("MULTICA_RUN_REAL_AGENT_SMOKE")=="1","Set MULTICA_RUN_REAL_AGENT_SMOKE=1 explicitly")
    os.umask(0o077)
    Scenario(Path(sys.argv[1]).resolve()).run()
