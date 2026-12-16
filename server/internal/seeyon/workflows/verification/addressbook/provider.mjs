#!/usr/bin/env node
// Real daemon protocol fixture for a local address book only. Work products and
// test outcomes are attached to the assigned Issue using the actual task token.
import fs from "node:fs";
import path from "node:path";
import readline from "node:readline";
import { createHash } from "node:crypto";
import { spawnSync } from "node:child_process";

if (process.argv.includes("--version")) {
  console.log("2.1.101 (Claude Code)");
  process.exit(0);
}
if (process.argv.slice(2, 4).join(" ") === "auth status") {
  console.log('{"loggedIn":true,"authMethod":"api_key"}');
  process.exit(0);
}
const role = fs.readFileSync("/fixture/role", "utf8").trim(),
  workspaceId = fs.readFileSync("/fixture/workspace-id", "utf8").trim();
const task = process.env.MULTICA_TASK_ID,
  agent = process.env.MULTICA_AGENT_ID,
  token = process.env.MULTICA_TOKEN;
const origin = process.env.MULTICA_SERVER_URL?.replace(/\/$/, "");
if (
  !["http://backend:8080", "http://frontend:3000"].includes(origin) ||
  process.env.MULTICA_WORKSPACE_ID !== workspaceId ||
  !task ||
  !token?.startsWith("mat_") ||
  agent !== fs.readFileSync("/fixture/agent-id", "utf8").trim()
)
  throw Error("Expected a scoped task on the opted-in local fixture role");
const session = "addressbook-" + task,
  emit = (f) => console.log(JSON.stringify(f));
const trace = (event, extra = {}) =>
  fs.appendFileSync(
    "/fixture/trace.jsonl",
    JSON.stringify({
      event,
      role,
      task,
      agent,
      time: new Date().toISOString(),
      ...extra,
    }) + "\n",
  );
const sha = (buf) => createHash("sha256").update(buf).digest("hex");
const mods = { frontend: "addressbook-ui.mjs", backend: "addressbook-api.mjs" };
const tests = {
  frontend: "addressbook-ui.test.mjs",
  backend: "addressbook-api.test.mjs",
  qa: "addressbook-e2e.test.mjs",
};
const expectedHashes = JSON.parse(
  fs.readFileSync("/fixture/source-digests.json", "utf8"),
);
const identities = JSON.parse(
  fs.readFileSync("/fixture/worker-identities.json", "utf8"),
);
const taskHeaders = {
  Authorization: "Bearer " + token,
  "X-Workspace-ID": workspaceId,
};
const delay = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const keyRE = /^[a-zA-Z0-9_-]+$/;
async function request(endpoint) {
  const response = await fetch(origin + endpoint, {
    headers: taskHeaders,
    redirect: "error",
    signal: AbortSignal.timeout(12000),
  });
  if (!response.ok) {
    const err = new Error(
      "Fixture API request failed " +
        response.status +
        " " +
        endpoint.split("?")[0],
    );
    err.status = response.status;
    throw err;
  }
  return response.json();
}
async function bytes(att) {
  const meta = await request("/api/attachments/" + att.id);
  const u = new URL(meta.download_url, origin);
  if (
    !["frontend", "backend", "127.0.0.1", "localhost"].includes(u.hostname) ||
    !["http:", "https:"].includes(u.protocol)
  )
    throw Error("External artifact storage is outside the isolated test");
  const url = new URL(u.pathname + u.search, origin);
  const resp = await fetch(url, {
    headers: taskHeaders,
    redirect: "error",
    signal: AbortSignal.timeout(15000),
  });
  if (!resp.ok)
    throw Error(
      "Unable to read linked fixture artifact " + att.id + " " + resp.status,
    );
  const out = Buffer.from(await resp.arrayBuffer());
  if (out.length > 128000) throw Error("Unexpected artifact size");
  return out;
}
function run(bin, args, cwd) {
  const r = spawnSync(bin, args, {
    cwd,
    encoding: "utf8",
    timeout: 60000,
    maxBuffer: 500000,
    env: process.env,
  });
  if (r.status !== 0) {
    const safe = (r.stderr || r.stdout || "")
      .replaceAll(token, "[redacted]")
      .slice(-650);
    throw Error(path.basename(bin) + " " + args[0] + " failed: " + safe);
  }
  return r.stdout;
}
async function assignedIssue() {
  const input = readline.createInterface({ input: process.stdin });
  for await (const line of input) {
    const f = JSON.parse(line);
    if (f.type === "control_request") {
      emit({
        type: "control_response",
        response: {
          subtype: "success",
          request_id: f.request_id,
          response: {},
        },
      });
      continue;
    }
    const content = f.message?.content;
    const text =
      typeof content === "string"
        ? content
        : Array.isArray(content)
          ? content.map((b) => b.text || "").join("\n")
          : "";
    const match = /Your assigned issue ID is:\s*([0-9a-f-]{36})/i.exec(text);
    if (match) return match[1];
  }
  throw Error("No assigned Issue in daemon input");
}
async function findStep(issue) {
  // The runner supplies only reference IDs and node policies here, never
  // credentials, source artifacts or simulated execution outcomes.
  for (const file of fs
    .readdirSync("/scenario")
    .filter((f) => /^[a-f0-9-]{36}\.json$/.test(f))) {
    const cfg = JSON.parse(
      fs.readFileSync(path.join("/scenario", file), "utf8"),
    );
    if (cfg.workspace_id !== workspaceId || file !== cfg.reference_id + ".json")
      continue;
    if (cfg.parent_id && cfg.parent_id !== issue.parent_issue_id) continue;
    let doc;
    try {
      doc = await request(
        "/api/seeyon/workflows/references/" + cfg.reference_id,
      );
    } catch (error) {
      if ([403, 404].includes(error.status)) continue;
      throw error;
    }
    if (doc.issue_id !== issue.parent_issue_id) continue;
    const execution = await request(
      "/api/seeyon/workflows/references/" + cfg.reference_id + "/execution",
    );
    const node = execution.nodes.find((n) => n.issue_id === issue.id);
    if (node && Object.hasOwn(cfg.steps, node.node_id))
      return { cfg, node, execution, step: cfg.steps[node.node_id] };
  }
  throw Error("Issue is not bound to a registered local address-book scenario");
}
async function takeInput(execution, producerKey, actor, out) {
  const producer = execution.nodes.find((n) => n.node_id === producerKey);
  if (!producer?.issue_id || !producer.dependency_accepted)
    throw Error("Unaccepted input " + producerKey);
  const attachments = await request(
    "/api/issues/" + producer.issue_id + "/attachments",
  );
  const list = Array.isArray(attachments)
    ? attachments
    : attachments.attachments;
  const filename = mods[actor],
    receiptName = "addressbook-" + actor + "-receipt.json";
  const ordered = list
    .slice()
    .sort((a, b) => String(b.created_at).localeCompare(String(a.created_at)));
  let receipt, receiptID;
  for (const a of ordered.filter((item) => item.filename === receiptName)) {
    const r = JSON.parse(await bytes(a));
    if (
      r.workspaceId === workspaceId &&
      r.issueId === producer.issue_id &&
      r.round === producer.round &&
      r.nodeId === producer.node_id &&
      r.role === actor &&
      r.taskId === producer.run_id &&
      r.agentId === identities[actor].agent_id &&
      r.runtimeId === identities[actor].runtime_id &&
      r.result === "pass"
    ) {
      receipt = r;
      receiptID = a.id;
      break;
    }
  }
  if (
    !receipt ||
    receipt.sha256[filename] !==
      expectedHashes[
        actor === "frontend" && producer.round > 1
          ? "addressbook-ui-v2.mjs"
          : filename
      ]
  )
    throw Error(
      "Missing verified " + actor + " delivery for this node and round",
    );
  for (const a of ordered.filter((item) => item.filename === filename)) {
    const blob = await bytes(a);
    if (sha(blob) === receipt.sha256[filename]) {
      fs.writeFileSync(path.join(out, filename), blob);
      return {
        nodeId: producerKey,
        issueId: producer.issue_id,
        round: producer.round,
        taskId: receipt.taskId,
        agentId: receipt.agentId,
        runtimeId: receipt.runtimeId,
        artifactId: a.id,
        receiptId: receiptID,
        sha256: sha(blob),
      };
    }
  }
  throw Error("Submitted source bytes differ from " + actor + " receipt");
}
let issueId;
try {
  emit({ type: "system", subtype: "init", session_id: session });
  issueId = await assignedIssue();
  const issue = await request("/api/issues/" + issueId);
  const { cfg, node, execution, step } = await findStep(issue);
  if (!keyRE.test(node.node_id)) throw Error("Unexpected fixture node ID");
  trace("claimed", {
    issueId,
    nodeId: node.node_id,
    round: node.round,
    action: step.action,
    cwd: process.cwd(),
  });
  if (step.action !== role && !(step.action === "deploy" && role === "qa"))
    throw Error("Fixture work was dispatched to the wrong role");
  const real = fs.realpathSync(process.cwd()),
    base = fs.realpathSync("/fixture/v8-" + role);
  if (real !== base && !real.startsWith(base + path.sep))
    throw Error("Daemon selected unexpected workdir: " + real);
  const dir = path.join(real, "addressbook-delivery", task);
  fs.mkdirSync(dir, { recursive: true });
  const proof = {
    workspaceId,
    ref: cfg.reference_id,
    role,
    issueId,
    nodeId: node.node_id,
    round: node.round,
    taskId: task,
    agentId: agent,
    workdir: real,
    runtimeId: identities[role].runtime_id,
    daemonId: identities[role].daemon_id,
    inputs: {},
    sha256: {},
  };
  if (step.hold_until && (!step.hold_round || step.hold_round === node.round)) {
    if (!keyRE.test(step.hold_until)) throw Error("Invalid release marker");
    trace("awaiting_release", { issueId, marker: step.hold_until });
    let elapsed = 0;
    while (!fs.existsSync("/scenario/" + step.hold_until)) {
      if (elapsed++ >= 300) throw Error("Fixture release timed out");
      await delay(1000);
    }
  }
  const payloads = [];
  if (role === "qa") {
    for (const actor of ["frontend", "backend"])
      proof.inputs[actor] = await takeInput(
        execution,
        step.sources[actor],
        actor,
        dir,
      );
  } else {
    const module = mods[role];
    const template =
      role === "frontend" && node.round > 1 ? "addressbook-ui-v2.mjs" : module;
    fs.copyFileSync("/fixture/templates/" + template, path.join(dir, module));
    payloads.push(module);
  }
  const suite = tests[role];
  fs.copyFileSync("/fixture/templates/" + suite, path.join(dir, suite));
  payloads.push(suite);
  const suites = [suite];
  if (role === "frontend" && node.round > 1) {
    const extra = "addressbook-ui-rework.test.mjs";
    fs.copyFileSync("/fixture/templates/" + extra, path.join(dir, extra));
    suites.push(extra);
    payloads.push(extra);
  }
  if (role === "qa" && proof.inputs.frontend.round > 1)
    process.env.ADDRESSBOOK_VERIFY_SCOPE_SUMMARY = "1";
  const result = run(
    process.execPath,
    ["--test", "--test-reporter=tap", ...suites],
    dir,
  );
  if (!/^# fail 0$/m.test(result) || !/^# pass [1-9]\d*$/m.test(result))
    throw Error("Test runner returned no passing evidence");
  const log = "addressbook-" + role + "-tests.tap";
  fs.writeFileSync(path.join(dir, log), result);
  payloads.push(log);
  if (role === "qa") payloads.push("addressbook-preview.html");
  for (const file of payloads)
    proof.sha256[file] = sha(fs.readFileSync(path.join(dir, file)));
  Object.assign(proof, {
    result: "pass",
    testsPassed: Number(/^# pass (\d+)$/m.exec(result)[1]),
  });
  if (step.action === "deploy") {
    const deploy = "/fixture/deploy",
      release = path.join(deploy, task);
    fs.mkdirSync(release, { recursive: true });
    for (const file of Object.values(mods))
      fs.copyFileSync(path.join(dir, file), path.join(release, file));
    fs.writeFileSync(
      path.join(release, "release.json"),
      JSON.stringify({
        workspaceId,
        reference: cfg.reference_id,
        issueId,
        taskId: task,
        frontend: proof.inputs.frontend.sha256,
        backend: proof.inputs.backend.sha256,
      }),
    );
    const pointer = path.join(deploy, task + ".current");
    fs.writeFileSync(pointer, task);
    fs.renameSync(pointer, path.join(deploy, "current"));
    const demo = "http://addressbook-demo:8081";
    const h = await fetch(demo + "/health", {
      signal: AbortSignal.timeout(10000),
    });
    const identity = await h.json();
    if (
      h.status !== 200 ||
      identity.taskId !== task ||
      identity.frontend !== proof.inputs.frontend.sha256 ||
      identity.backend !== proof.inputs.backend.sha256
    )
      throw Error("Deployed release identity or source digest mismatch");
    const page = await fetch(
      demo +
        "/?department=engineering&includeChildren=true&q=" +
        encodeURIComponent("林"),
    );
    const html = await page.text();
    const denied = await fetch(
      demo + "/api/people?department=external&includeChildren=true",
    );
    if (
      page.status !== 200 ||
      !html.includes('data-person="a"') ||
      !html.includes('data-person="b"') ||
      html.includes('data-person="c"') ||
      denied.status !== 403
    )
      throw Error("Published address book HTTP checks failed");
    const report = "addressbook-deployment.json";
    fs.writeFileSync(
      path.join(dir, report),
      JSON.stringify(
        {
          release: identity,
          health: h.status,
          search: page.status,
          denied: denied.status,
        },
        null,
        2,
      ),
    );
    proof.sha256[report] = sha(fs.readFileSync(path.join(dir, report)));
    payloads.push(report);
    proof.deployment = { status: "verified", checks: 3 };
  }
  const receipt = "addressbook-" + role + "-receipt.json";
  fs.writeFileSync(path.join(dir, receipt), JSON.stringify(proof, null, 2));
  payloads.push(receipt);
  const update = ["issue", "update", issueId, "--status", "in_review"];
  for (const file of payloads) update.push("--attachment", file);
  run("/fixture/bin/multica", [...update, "--output", "json"], dir);
  run(
    "/fixture/bin/multica",
    [
      "issue",
      "comment",
      "add",
      issueId,
      "--content",
      "通讯录 " +
        role +
        " 实际通过 " +
        proof.testsPassed +
        " 项测试。交付文件、TAP 和 SHA-256 收据已附本任务。",
      "--output",
      "json",
    ],
    dir,
  );
  trace("delivered", {
    issueId,
    nodeId: node.node_id,
    round: node.round,
    testsPassed: proof.testsPassed,
    sha256: proof.sha256,
    inputs: proof.inputs,
  });
  emit({
    type: "result",
    subtype: "success",
    is_error: false,
    result:
      "Completed " +
      proof.testsPassed +
      " real address book checks. " +
      receipt,
    session_id: session,
    usage: { input_tokens: 0, output_tokens: 0 },
  });
} catch (e) {
  const msg = String(e.message).replaceAll(token, "[redacted]").slice(-800);
  trace("failed", { issueId, error: msg });
  emit({
    type: "result",
    subtype: "error_during_execution",
    is_error: true,
    result: msg,
    session_id: session,
  });
  process.exitCode = 1;
} finally {
  // The SDK daemon keeps its bidirectional stdin pipe open. This fixture has
  // delivered its one result and must not stay alive waiting for more frames.
  process.stdin.destroy();
}
