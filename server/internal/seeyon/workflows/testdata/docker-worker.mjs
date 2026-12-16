import { readFile, writeFile, access } from 'node:fs/promises';
import { setTimeout as delay } from 'node:timers/promises';

// This fixture exercises the daemon protocol without resolving any installed agent CLI.
const who = process.env.WORKFLOW_TEST_WORKER;
if (!['alice', 'bob'].includes(who)) throw new Error('Explicit test worker identity required');
const root = '/verification';
const configPath = `${root}/worker-${who}.private.json`;
for (;;) {
  try { await access(configPath); break; } catch { await delay(500); }
}
const config = JSON.parse(await readFile(configPath, 'utf8'));
const base = 'http://backend:8080';
const capabilities = 'ldap-execution-lease-v1,local-worktree-v1,task-supplement-v1';
async function request(path, method = 'GET', body, token) {
  const response = await fetch(base + path, {
    method,
    headers: { 'Content-Type': 'application/json', 'X-Workspace-ID': config.workspaceId, 'X-Client-Capabilities': capabilities, ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  });
  if (!response.ok) {
    const failure = await response.json().catch(() => ({}));
    throw new Error(`${method} ${path}: ${response.status} ${failure.code ?? 'request_failed'}`);
  }
  return response.json();
}
const login = await request('/auth/ldap', 'POST', { username: who, password: config.password });
const token = login.token;
const registration = await request('/api/daemon/register', 'POST', {
  workspace_id: config.workspaceId, daemon_id: `workflow-verification-${who}-${config.workspaceId}`, device_name: `Controlled worker ${who}`, cli_version: 'workflow-verification',
  runtimes: [{ name: `Controlled protocol worker ${who}`, type: 'claude', version: 'fixture', status: 'online' }],
}, token);
const runtimeId = registration.runtimes[0].id;
await writeFile(`${root}/worker-${who}.ready.json`, JSON.stringify({ runtimeId, userId: login.user.id, workspaceId: config.workspaceId }), {mode:0o600});
const receipts = [];
console.log(JSON.stringify({event:'registered',who,runtimeId}));
let heartbeat = 0;
for (;;) {
  try {
    if (Date.now()-heartbeat > 10000) {
      await request('/api/daemon/heartbeat','POST',{runtime_id:runtimeId},token);
      heartbeat=Date.now();
    }
    const {task} = await request(`/api/daemon/runtimes/${runtimeId}/tasks/claim`,'POST',{},token);
    if (!task) { await delay(500);continue; }
    await request(`/api/daemon/tasks/${task.id}/authorization`,'POST',{},task.execution_control_token);
    await request(`/api/daemon/tasks/${task.id}/start`,'POST',{
      capabilities:['task-supplement-v1'],runtime_id:runtimeId,dispatched_at:task.dispatched_at,
    },task.execution_control_token);
    if (task.issue_id) {
      await request(`/api/issues/${task.issue_id}`,'PUT',{status:'in_review'},task.auth_token);
    }
    await request(`/api/daemon/tasks/${task.id}/complete`,'POST',{output:'Controlled protocol fixture delivered this round; no model or user files were accessed.'},task.execution_control_token);
    receipts.push({taskId:task.id,issueId:task.issue_id,runtimeId,authToken:task.auth_token,controlToken:task.execution_control_token});
    await writeFile(`${root}/worker-${who}.receipts.private.json`,JSON.stringify(receipts),{mode:0o600});
    console.log(JSON.stringify({event:'completed',who,taskId:task.id,issueId:task.issue_id}));
  } catch (error) {
    console.log(JSON.stringify({event:'retry',who,error:String(error)}));
    await delay(1000);
  }
}
