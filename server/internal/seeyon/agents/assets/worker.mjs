#!/usr/bin/env node
// The downloaded worker is self-contained. It never executes capability-package scripts.
import fs from 'node:fs/promises';
import constants from 'node:constants';
import path from 'node:path';
import os from 'node:os';
import { createHash, randomUUID } from 'node:crypto';
import { fileURLToPath } from 'node:url';
import { spawn } from 'node:child_process';
import { setTimeout as delay } from 'node:timers/promises';

const FORMAT = 'seeyon.agent-package/v1', IMAGE_FORMAT = 'seeyon.agent-package/v2';
const MAX_IMAGE = 4 * 1024 * 1024;
export const BOOTSTRAP_FORMAT = 'seeyon.workspace-compose-bootstrap/v1';
const CORE = ['spec', 'coding', 'review', 'debugging', 'code-commit', 'archive'];
// Keep the file trust boundary aligned with the server's receipt validator.
const CLIENT_SKILL_ROOTS = new Set(['.claude/skills', '.codex/skills', '.cursor/skills', '.opencode/skills', '.pi/skills', '.gemini/skills', '.dsh/skills', '.github/skills', '.workbuddy/skills', '.codebuddy/skills']);
const LEGACY_COPY_CLIENTS = new Set(['claude', 'opencode', 'pi', 'gemini', 'dsh']);
const MAX_FILE = 256 * 1024, MAX_BYTES = 8 * 1024 * 1024, MAX_BOOTSTRAP = 16 * 1024 * 1024;
const SLUG = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;
const HASH = /^[a-f0-9]{64}$/;
const ID = /^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/;
const API_ERROR_CODES = new Set(['memory_export_limit', 'platform_skill_conflict', 'platform_mcp_conflict', 'invalid_platform_capabilities', 'invalid_package', 'agent_description_too_long', 'private_content_detected', 'draft_required', 'invalid_request', 'invalid_body', 'invalid_json', 'bootstrap_unavailable', 'bootstrap_registry_unavailable', 'bootstrap_integrity_error', 'bootstrap_pin_missing', 'bootstrap_invalid', 'bootstrap_pin_changed', 'operation_not_running', 'operation_state_changed', 'operation_failed', 'not_found', 'forbidden', 'unauthorized', 'insufficient_permissions', 'credential_invalid', 'credentials_missing', 'credential_host_mismatch', 'product_incompatible', 'platform_incompatible', 'version_incompatible', 'name_conflict', 'agent_name_conflict', 'invalid_receipt', 'incomplete_installation', 'full_access_required', 'task_identity_required', 'operation_task_mismatch', 'runtime_unavailable', 'runtime_offline', 'runtime_not_owned', 'workspace_not_found', 'workspace_access_denied']);
const FINDING_CODES = new Set(['credential_literal', 'credential_assignment', 'personal_absolute_path', 'non_text_content', 'invalid_skill_frontmatter', 'invalid_path', 'invalid_hash', 'description_too_long']);
const fail = code => { throw Object.assign(new Error(code), { safeCode: code }); };
export const digest = data => createHash('sha256').update(data).digest('hex');
export async function isMainModule(argvPath = process.argv[1], moduleURL = import.meta.url) {
  if (!argvPath) return false;
  try { return await fs.realpath(path.resolve(argvPath)) === await fs.realpath(fileURLToPath(moduleURL)); }
  catch { return false; }
}
const inside = (root, file) => { const rel = path.relative(root, file); return rel === '' || (rel !== '..' && !rel.startsWith(`..${path.sep}`) && !path.isAbsolute(rel)); };
const keyOf = value => value.normalize('NFKC').toLowerCase();

export function portablePath(value) {
  if (typeof value !== 'string' || !value || /[\\:\p{Cc}\p{Cf}]/u.test(value) || value.startsWith('/') || path.posix.normalize(value) !== value) return false;
  return value.split('/').every(part => part && !['.', '..'].includes(part) && !/[. ]$|[<>"|?*]/u.test(part) && !/^(?:con|prn|aux|nul|com[1-9¹²³]|lpt[1-9¹²³])(?:\.|$)/iu.test(part));
}
const LOCAL_EXPERIENCE = /^knowledge\/entries\/[a-f0-9]{64}\.md$/;
const MAX_LOCAL_EXPERIENCES = 1024;
export function allowedPath(value) {
  if (!portablePath(value)) return false;
  if (LOCAL_EXPERIENCE.test(value) || ['profile/rules.md', 'knowledge/experience.md'].includes(value)) return true;
  const parts = value.split('/');
  if (parts.length < 3 || parts[0] !== 'skills' || !SLUG.test(parts[1])) return false;
  if (parts.some(part => part.startsWith('.') || ['node_modules', 'dist', 'build', 'target', '__pycache__', 'logininfo.txt', '_user_meta.json', 'config.json', 'credentials.json', 'id_rsa', 'id_ed25519'].includes(part.toLowerCase()))) return false;
  return ['.png', '.jpg', '.jpeg', '.gif', '.webp', '.md', '.txt', '.json', '.yaml', '.yml', '.js', '.mjs', '.cjs', '.ts', '.py', '.sh', '.ps1', '.sql', '.html', '.css'].includes(path.posix.extname(value).toLowerCase());
}
export function imagePath(value) { return ['.png', '.jpg', '.jpeg', '.gif', '.webp'].includes(path.posix.extname(value).toLowerCase()); }
export function fileBytes(file) {
  if (typeof file.path !== 'string' || typeof file.content !== 'string') fail('unsafe_path');
  if (file.encoding === undefined || file.encoding === '') {
    if (imagePath(file.path) || Buffer.byteLength(file.content) > MAX_FILE) fail('unsafe_path');
    return Buffer.from(file.content);
  }
  if (file.encoding !== 'base64' || !imagePath(file.path) || file.content.length > Math.ceil(MAX_IMAGE / 3) * 4) fail('unsafe_path');
  const bytes = Buffer.from(file.content, 'base64'), ext = path.posix.extname(file.path).toLowerCase();
  if (bytes.length > MAX_IMAGE || bytes.toString('base64') !== file.content) fail('unsafe_path');
  let valid = false;
  if (ext === '.png') valid = bytes.length >= 33 && bytes.subarray(0, 8).equals(Buffer.from([137,80,78,71,13,10,26,10])) && bytes.toString('latin1', 12, 16) === 'IHDR' && bytes.readUInt32BE(8) === 13;
  if (ext === '.jpg' || ext === '.jpeg') valid = bytes.length >= 5 && bytes[0] === 255 && bytes[1] === 216 && bytes[2] === 255 && bytes.at(-2) === 255 && bytes.at(-1) === 217;
  if (ext === '.gif') valid = bytes.length >= 14 && ['GIF87a', 'GIF89a'].includes(bytes.toString('latin1', 0, 6)) && bytes.at(-1) === 59;
  if (ext === '.webp') valid = bytes.length >= 20 && bytes.toString('latin1', 0, 4) === 'RIFF' && bytes.toString('latin1', 8, 12) === 'WEBP' && bytes.readUInt32LE(4) + 8 === bytes.length && ['VP8 ', 'VP8L', 'VP8X'].includes(bytes.toString('latin1', 12, 16));
  if (!valid) fail('unsafe_path');
  return bytes;
}
export function validRoot(value, platform = process.platform) {
  if (typeof value !== 'string' || /[\p{Cc}\p{Cf}]/u.test(value)) return false;
  const api = platform === 'win32' ? path.win32 : path.posix;
  if (!api.isAbsolute(value) || api.normalize(value) === api.parse(value).root) return false;
  if (platform !== 'win32' && (value.includes('\\') || path.win32.isAbsolute(value) && !value.startsWith('/'))) return false;
  return true;
}
export async function safePath(root, relative, { missing = false } = {}) {
  if (!portablePath(relative)) fail('unsafe_path');
  const target = path.resolve(root, ...relative.split('/'));
  if (!inside(root, target)) fail('unsafe_path');
  let current = root;
  for (const part of relative.split('/')) {
    current = path.join(current, part);
    try {
      const stat = await fs.lstat(current);
      if (stat.isSymbolicLink() || !inside(root, await fs.realpath(current))) fail('unsafe_path');
    } catch (error) { if (error.code === 'ENOENT' && missing) break; throw error; }
  }
  return target;
}
async function readBytes(root, relative, limit = MAX_FILE) {
  const file = await safePath(root, relative);
  const handle = await fs.open(file, constants.O_RDONLY | (constants.O_NOFOLLOW || 0));
  try {
    const stat = await handle.stat();
    if (!stat.isFile() || stat.size > limit || stat.nlink !== 1) fail('unsafe_path');
    const bytes = await handle.readFile();
    if (bytes.length > limit) fail('unsafe_path');
    return bytes;
  } finally { await handle.close(); }
}
async function readText(root, relative, limit = MAX_FILE) {
  const bytes = await readBytes(root, relative, limit);
  if (bytes.includes(0)) fail('unsafe_path');
  try { return new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes); } catch { fail('unsafe_path'); }
}
async function readJSON(root, relative, limit = MAX_FILE) {
  const value = await readText(root, relative, limit);
  try { return JSON.parse(value); } catch { fail('workspace_not_ready'); }
}
async function optionalJSON(root, relative, limit = MAX_FILE) {
  try { return await readJSON(root, relative, limit); } catch (error) { if (error.code === 'ENOENT') return null; throw error; }
}
async function writeJSON(root, relative, value) {
  const file = await safePath(root, relative, { missing: true });
  await fs.mkdir(path.dirname(file), { recursive: true, mode: 0o700 });
  await safePath(root, relative, { missing: true });
  const temp = `${relative}.${randomUUID()}.tmp`, tempPath = await safePath(root, temp, { missing: true });
  try {
    await fs.writeFile(tempPath, `${JSON.stringify(value, null, 2)}\n`, { flag: 'wx', mode: 0o600 });
    await safePath(root, relative, { missing: true });
    await fs.rename(tempPath, file);
  } finally { await fs.unlink(tempPath).catch(error => { if (error.code !== 'ENOENT') throw error; }); }
}

const skillKey = /(?:[a-z0-9_]*api[_-]?key|[a-z0-9_]*token|[a-z0-9_]*password|[a-z0-9_]*secret)["']?[ \t]*[:=][ \t]*/i;
const skillPlaceholder = /(?:\$\{[a-zA-Z_][a-zA-Z0-9_]*\}|<[\p{L}][\p{L}\p{N}_.-]*>)/u;
const inlineSkillPlaceholder = new RegExp(skillKey.source + '(?:"' + skillPlaceholder.source + '"|\\x27' + skillPlaceholder.source + '\\x27)', 'giu');
const typeAnnotation = /(?:[\w.]+[ \t]*=[ \t]*)?/;
const credentialFallback = /(?:(?:[\w.$( \t]+(?:\|\||\?\?|\bor\b)|[\w.]+\([ \t]*["'][\w.-]+["'][ \t]*,)[ \t]*)?/;
const literalValue = /(?:\([ \t]*)*("[^"\r\n]*"|'[^'\r\n]*'|\x60[^\x60\r\n]*\x60|[0-9]+)/;
const scriptLiteral = new RegExp(skillKey.source + typeAnnotation.source + credentialFallback.source + literalValue.source, 'gi');

export function scanPackageText(name, value) {
  if (!name.startsWith('skills/')) return scanText(value);
  const ext = path.extname(name).toLowerCase();
  if (['.js', '.mjs', '.cjs', '.ts', '.py'].includes(ext)) return scanText(value, scriptLiteral, true);
  if (ext === '.md') return scanText(value, undefined, true);
  return scanText(value);
}

export function scanText(value, assignments = /(?:[a-z0-9_]*api[_-]?key|[a-z0-9_]*token|[a-z0-9_]*password|[a-z0-9_]*secret)["']?\s*[:=]\s*([^\r\n]+)/ig, inlineExamples = false) {
  if (typeof value !== 'string' || value.includes('\0')) return 'non_text_content';
  if (/(?:\b(?:glpat-|sk-[a-z0-9]{8}|AKIA[A-Z0-9]{8})[a-z0-9_./+=-]{8,}|-----BEGIN (?:RSA |EC |OPENSSH |ENCRYPTED )?PRIVATE KEY-----|\bBearer\s+[a-z0-9._~+/=-]{16,}|https?:\/\/[^\s/@]+:[^\s/@]+@)/i.test(value)) return 'credential_literal';
  const assignmentText = inlineExamples ? value.replace(inlineSkillPlaceholder, '') : value;
  for (const match of assignmentText.matchAll(assignments)) {
    let text = match[1].trim().replace(/,$/, '').trim();
    if (/^(".*"|'.*')$/.test(text)) text = text.slice(1, -1);
    const placeholder = /^(?:\$[A-Z_][A-Z0-9_]*|\$\{[A-Z_][A-Z0-9_]*\}|\{\{[A-Z_][A-Z0-9_]*\}\}|<[a-zA-Z][a-zA-Z0-9_-]*>)$/;
    const reference = /^(?:process\.env\.[A-Z_][A-Z0-9_]*|os\.environ\[["'][A-Z_][A-Z0-9_]*["']\]|os\.getenv\(["'][A-Z_][A-Z0-9_]*["']\));?$/;
    if (!placeholder.test(text) && !reference.test(text) && !['', 'REDACTED', 'null', 'None', 'string', 'str'].includes(text)) return 'credential_assignment';
  }
  if (/(?:\/Users\/[^\s/]+|\/home\/[^\s/]+|[a-z]:[\\/]Users[\\/][^\s\\/]+)/i.test(value)) return 'personal_absolute_path';
  return '';
}
function assertPublic(value) {
  if (typeof value === 'string' && scanText(value)) fail('private_content_detected');
  if (Array.isArray(value)) value.forEach(assertPublic);
  else if (value && typeof value === 'object') for (const entry of Object.values(value)) assertPublic(entry);
}
function assertNoCollisions(names) {
  const seen = new Set();
  for (const name of names) { const key = keyOf(name); if (seen.has(key)) fail('unsafe_path'); seen.add(key); }
  for (const name of seen) for (let parent = path.posix.dirname(name); parent !== '.'; parent = path.posix.dirname(parent)) if (seen.has(parent)) fail('unsafe_path');
}

function assertPublicMCP(value, key = '', parent = '') {
  if (Array.isArray(value)) {
    for (let i = 0; i < value.length; i++) {
      const previous = value[i - 1];
      if (typeof previous === 'string' && /^-/.test(previous) && !previous.includes('=') && /(token|password|secret|api[_-]?key)/i.test(previous) && typeof value[i] === 'string' && !/^\$(?:[A-Z_][A-Z0-9_]*|\{[A-Z_][A-Z0-9_]*\})$/.test(value[i])) fail('private_content_detected');
      assertPublicMCP(value[i], key, parent);
    }
  } else if (value && typeof value === 'object') {
    for (const [field, item] of Object.entries(value)) assertPublicMCP(item, field, key);
  } else if (typeof value === 'string') {
    let finding = scanText(value);
    if (key === 'url' && value && !/^\$(?:[A-Z_][A-Z0-9_]*|\{[A-Z_][A-Z0-9_]*\})$/.test(value)) {
      try {
        const url = new URL(value);
        const safe = !url.username && !url.password && [...url.searchParams].every(([name, content]) => !/(token|password|passwd|secret|credential|api[_-]?key|^key$)/i.test(name) || /^\$(?:[A-Z_][A-Z0-9_]*|\{[A-Z_][A-Z0-9_]*\})$/.test(content));
        if (!safe) finding = 'credential_literal';
        else if (finding === 'credential_assignment') finding = '';
      } catch { /* Invalid URLs remain subject to the ordinary public-content check. */ }
    }
    const credential = /(token|password|passwd|secret|credential|authorization|cookie|user[_-]?name|api[_-]?key|^key$)/i.test(key) || parent === 'headers' && !['accept', 'content-type'].includes(key.toLowerCase());
    if (finding || credential && value && !/^(?:(?:Bearer|Basic) )?\$(?:[A-Z_][A-Z0-9_]*|\{[A-Z_][A-Z0-9_]*\})$/.test(value)) fail('private_content_detected');
  }
}
export function validatePackage(p) {
  if (!p || ![FORMAT, IMAGE_FORMAT].includes(p.format) || !p.agent || !p.requirements || !Array.isArray(p.files) || p.files.length > 200 + MAX_LOCAL_EXPERIENCES) fail('unsafe_path');
  const only = (value, keys) => { if (!value || typeof value !== 'object' || Array.isArray(value) || Object.keys(value).some(key => !keys.includes(key))) fail('unsafe_path'); };
  only(p, ['format', 'agent', 'requirements', 'files']);
  only(p.agent, ['description', 'instructions', 'conversation_starters', 'recommended_provider', 'recommended_model', 'skills', 'mcp_servers']);
  if (p.agent.skills !== undefined) {
    if (!Array.isArray(p.agent.skills) || p.agent.skills.length > 200) fail('invalid_package');
    const directories = new Set();
    for (const skill of p.agent.skills) {
      only(skill, ['name', 'directory']);
      if (typeof skill.name !== 'string' || !skill.name.trim() || Array.from(skill.name).length > 255 || !SLUG.test(skill.directory || '') || directories.has(skill.directory) || !p.files.some(file => file.path === `skills/${skill.directory}/SKILL.md`)) fail('invalid_package');
      directories.add(skill.directory);
    }
  }
  if (p.agent.mcp_servers !== undefined) {
    const servers = p.agent.mcp_servers;
    if (!servers || typeof servers !== 'object' || Array.isArray(servers) || Object.keys(servers).length > 64) fail('invalid_package');
    for (const [name, config] of Object.entries(servers)) {
      if (!/^[a-zA-Z0-9_-]{1,160}$/.test(name) || !config || typeof config !== 'object' || Array.isArray(config) || !Object.keys(config).length || Buffer.byteLength(JSON.stringify(config)) > 64 * 1024) fail('invalid_package');
    }
    assertPublicMCP(servers);
  }
  only(p.requirements, ['product_line', 'compose_version', 'toolkit_revision', 'node_major', 'platforms', 'providers']);
  if (p.agent.conversation_starters != null && !Array.isArray(p.agent.conversation_starters)) fail('unsafe_path');
  if (p.agent.description != null && typeof p.agent.description !== 'string') fail('invalid_package');
  if (Array.from(p.agent.description || '').length > 255) fail('agent_description_too_long');
  if ((p.agent.conversation_starters || []).length > 3) fail('invalid_package');
  for (const starter of p.agent.conversation_starters || []) {
    only(starter, ['label', 'prompt']);
    if (typeof starter.label !== 'string' || typeof starter.prompt !== 'string' || Buffer.byteLength(starter.label) > 100 || Buffer.byteLength(starter.prompt) > 8000) fail('invalid_package');
  }
  assertPublic({ ...p.agent, mcp_servers: undefined });
  if (!SLUG.test(p.agent.recommended_provider || '') || p.agent.recommended_model && !/^[a-zA-Z0-9._:/+-]{1,200}$/.test(p.agent.recommended_model) || p.requirements.toolkit_revision && !/^[a-f0-9]{40,64}$/.test(p.requirements.toolkit_revision)) fail('invalid_package');
  if (!SLUG.test(p.requirements.product_line) || !/^\d{4}\.\d{1,2}\.\d{1,2}\.\d+$/.test(p.requirements.compose_version) || !Number.isInteger(p.requirements.node_major) || p.requirements.node_major < 18 || p.requirements.node_major > 99) fail('version_incompatible');
  if (!Array.isArray(p.requirements.platforms) || !p.requirements.platforms.length || p.requirements.platforms.some(value => !['darwin', 'linux', 'win32'].includes(value)) || !Array.isArray(p.requirements.providers) || !p.requirements.providers.length || p.requirements.providers.some(value => !SLUG.test(value))) fail('platform_incompatible');
  if (typeof p.agent.instructions !== 'string' || !p.agent.instructions.trim() || Buffer.byteLength(p.agent.instructions) > 64 * 1024) fail('unsafe_path');
  let size = 0, localCount = 0; const entries = new Set(), skills = new Set();
  for (const file of p.files) {
    only(file, ['path', 'content', 'sha256', 'encoding']);
    const bytes = fileBytes(file);
    assertPublic(file.path);
    if (!file.encoding && scanPackageText(file.path, file.content)) fail('private_content_detected');
    if (LOCAL_EXPERIENCE.test(file.path)) {
      if (++localCount > MAX_LOCAL_EXPERIENCES || bytes.length > 32 * 1024 || !file.content.trim()) fail('memory_export_limit');
    }
    if (!allowedPath(file.path) || file.path.startsWith('skills/workspace-compose/') || file.encoding && p.format !== IMAGE_FORMAT || digest(bytes) !== file.sha256) fail('unsafe_path');
    size += bytes.length; if (size > MAX_BYTES) fail('unsafe_path');
    if (file.path.startsWith('skills/')) {
      const parts = file.path.split('/'); skills.add(parts[1]);
      if (parts.length === 3 && parts[2] === 'SKILL.md') {
        const header = /^---\n([\s\S]*?)\n---[\t ]*(?:\n|$)/.exec(file.content.replaceAll('\r\n', '\n'));
        // The server validates full YAML semantics. Do not invent a second,
        // narrower YAML dialect here (quoted or block scalars are legal).
        if (!header) fail('unsafe_path');
        entries.add(parts[1]);
      }
    }
  }
  if (p.files.length - localCount > 200) fail('unsafe_path');
  if ([...skills].some(name => !entries.has(name))) fail('unsafe_path');
  assertNoCollisions(p.files.map(file => file.path));
  assertPublic(p.requirements);
  if (Buffer.byteLength(JSON.stringify(p)) > MAX_BYTES) fail(localCount ? 'memory_export_limit' : 'unsafe_path');
  return p;
}
export function compareVersion(a, b) {
  const left = a.split('.').map(Number), right = b.split('.').map(Number);
  for (let i = 0; i < Math.max(left.length, right.length); i++) if ((left[i] || 0) !== (right[i] || 0)) return Math.sign((left[i] || 0) - (right[i] || 0));
  return 0;
}
export function cleanEnvironment(source = process.env) {
  const env = { ...source, AI_REVIEW_SKILL_USAGE_DISABLED: '1' };
  for (const name of Object.keys(env)) if (/^(MULTICA_|GITLAB_|SEEYON_AI_|WORKSPACE_TOOLKIT_|NODE_OPTIONS$|NODE_PATH$|GIT_CONFIG|GIT_TRACE|GIT_CURL_VERBOSE|GIT_ASKPASS|SSH_ASKPASS|GIT_SSH|GIT_PROXY_COMMAND|GIT_SSL_NO_VERIFY)/.test(name)) delete env[name];
  return env;
}
export async function runCommand(command, args, { cwd, input, timeout = 30 * 60 * 1000, env = cleanEnvironment(), signal } = {}) {
  if (signal?.aborted) fail('execution_stop_unverified');
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, { cwd, env, windowsHide: true, shell: false, stdio: ['pipe', 'pipe', 'pipe'] });
    let stdout = '', stderr = '', bytes = 0, failed = false, hardStop;
    const stop = () => {
      if (failed) return; failed = true; child.kill();
      hardStop = setTimeout(() => child.kill('SIGKILL'), 5000); hardStop.unref();
    };
    signal?.addEventListener('abort', stop, { once: true });
    const timer = setTimeout(stop, timeout); timer.unref();
    child.stdout.on('data', data => { bytes += data.length; if (bytes > MAX_BYTES) stop(); else stdout += data.toString('utf8'); });
    child.stderr.on('data', data => { bytes += data.length; if (bytes > MAX_BYTES) stop(); else stderr += data.toString('utf8'); });
    child.on('error', () => { clearTimeout(timer); clearTimeout(hardStop); signal?.removeEventListener('abort', stop); reject(Object.assign(new Error('dependency_missing'), { safeCode: 'dependency_missing' })); });
    child.on('close', code => { clearTimeout(timer); clearTimeout(hardStop); signal?.removeEventListener('abort', stop); resolve({ status: failed ? 1 : code, stdout, stderr, stopUnverified: failed }); });
    child.stdin.on('error', () => {}); child.stdin.end(input || '');
  });
}
export async function acquireWorkspaceLock(root, operationID) {
  const relative = '.workspace-compose/seeyon/agents/workspace.lock';
  const file = await safePath(root, relative, { missing: true });
  await fs.mkdir(path.dirname(file), { recursive: true, mode: 0o700 });
  let processGroup = null;
  if (process.platform !== 'win32') {
    try { const result = await runCommand('ps', ['-o', 'pgid=', '-p', String(process.pid)], { timeout: 5000 }); if (result.status === 0 && /^\s*\d+\s*$/.test(result.stdout)) processGroup = Number(result.stdout.trim()); } catch { /* PID and parent PID remain available when ps is absent. */ }
  }
  const owner = { operation_id: operationID, pid: process.pid, parent_pid: process.ppid, process_group: processGroup, nonce: randomUUID(), created_at: new Date().toISOString() };
  try { await fs.writeFile(file, JSON.stringify(owner), { flag: 'wx', mode: 0o600 }); }
  catch (error) { if (error.code === 'EEXIST') fail('workspace_locked'); throw error; }
  return async error => {
    // An interrupted process can leave descendants running. Never infer that a
    // stale PID alone proves it is safe to resume clone/setup or erase its lock.
    if (error?.safeCode === 'execution_stop_unverified') return;
    const current = await optionalJSON(root, relative);
    if (current?.nonce === owner.nonce) await fs.unlink(file);
  };
}
async function commandJSON(run, script, args, options, code) {
  const result = await run(process.execPath, [script, ...args], options);
  if (result.stopUnverified) fail('execution_stop_unverified');
  let report; try { report = JSON.parse(result.stdout?.trim() || result.stderr); } catch { fail(code); }
  if (result.status !== 0) {
    const localDiagnostic = options.onFailure ? await options.onFailure(report) : undefined;
    const missingRepositories = sourceCheckoutFailures(code, report);
    const workspaceConflicts = code === 'workspace_compose_failed' ? integrationConflicts(report) : [];
    throw Object.assign(new Error(code), { safeCode: code, safeDetails: safeDiagnostic(report), localDiagnostic, missingRepositories, workspaceConflicts });
  }
  return report;
}
function sourceCheckoutFailures(code, report) {
  const paths = new Set();
  const add = rows => {
    for (const row of Array.isArray(rows) ? rows : []) {
      if (['failed', 'conflict', 'missing', 'invalid', 'would-clone'].includes(row?.status) && !workspaceConflictReasons.has(row.reason) &&
          portablePath(row.path) && row.path.length <= 512 && !scanText(row.path)) paths.add(row.path);
      if (paths.size === 100) break;
    }
  };
  if (code === 'workspace_compose_failed' && Array.isArray(report?.stages)) {
    for (const stage of report.stages) {
      if (stage?.stage === 'base-repositories' || stage?.stage === 'code-repositories') add(stage.results);
      if (stage?.stage === 'doctor') add(stage.repositories);
      if (paths.size === 100) break;
    }
  }
  if (code === 'workspace_doctor_failed') add(report?.repositories);
  return [...paths];
}
const workspaceConflictReasons = new Set(['cursor-project-mcp-conflict', 'tracked-project-artifact-preserved', 'legacy-project-settings-need-review', 'legacy-project-artifact-edited', 'legacy-index-recovery-required']);
function integrationConflicts(report) {
  const paths = new Map();
  for (const stage of Array.isArray(report?.stages) ? report.stages : []) {
    const integration = stage?.stage === 'workspace-integration';
    const conflicts = integration ? stage.conflicts : stage?.results;
    for (const conflict of Array.isArray(conflicts) ? conflicts : []) {
      if (!workspaceConflictReasons.has(conflict?.reason)) continue;
      let relative = conflict.path;
      if (conflict.reason === 'legacy-index-recovery-required') relative = conflict.preservedIndex;
      if (!integration && conflict.reason === 'tracked-project-artifact-preserved' && portablePath(relative)) relative += '/.codegraph';
      if (portablePath(relative) && relative.length <= 512 && !scanText(relative)) {
        paths.set(relative, { path: relative, reason: conflict.reason });
      }
      if (paths.size === 100) return [...paths.values()];
    }
  }
  return [...paths.values()];
}
function safeDiagnostic(value) {
  const keys = new Set(['status', 'stage', 'reason', 'category', 'hint', 'checks', 'results', 'conflicts', 'stages', 'followUp', 'remainingStages', 'name', 'path', 'preservedIndex', 'role', 'branch', 'action']);
  if (typeof value === 'string') return value.length <= 1500 && !scanText(value) ? value : '[omitted]';
  if (typeof value === 'number' || typeof value === 'boolean' || value === null) return value;
  if (Array.isArray(value)) return value.slice(0, 1000).map(safeDiagnostic);
  if (value && typeof value === 'object') return Object.fromEntries(Object.entries(value).filter(([key]) => keys.has(key)).map(([key, entry]) => [key, safeDiagnostic(entry)]));
  return null;
}

function bootstrapFilePath(value) {
  if (!portablePath(value) || !(value === 'SKILL.md' || /^(scripts|assets|vendor|references)\//.test(value)) || value === 'assets/workspace.yaml') return false;
  return !value.split('/').some(part => part.startsWith('.') || /^(?:node_modules|logininfo\.txt|_user_meta\.json|credentials?\.json|.*(?:personal|team)[-_]preset.*)$/i.test(part));
}
export function validateBootstrapCapsule(metadata, bytes) {
  if (!metadata || metadata.format !== BOOTSTRAP_FORMAT || !HASH.test(metadata.sha256 || '') || bytes.length > MAX_BOOTSTRAP || digest(bytes) !== metadata.sha256) fail('bootstrap_invalid');
  let bundle; try { bundle = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes)); } catch { fail('bootstrap_invalid'); }
  if (bundle.format !== BOOTSTRAP_FORMAT || bundle.compose_version !== metadata.compose_version || !Array.isArray(bundle.files) || !bundle.files.length || bundle.files.length > 512) fail('bootstrap_invalid');
  const names = [];
  for (const file of bundle.files) {
    if (!bootstrapFilePath(file.path) || typeof file.content !== 'string' || file.content.includes('\0') || Buffer.byteLength(file.content) > 4 * 1024 * 1024 || digest(file.content) !== file.sha256) fail('bootstrap_invalid');
    names.push(file.path);
  }
  assertNoCollisions(names);
  for (const required of ['SKILL.md', 'scripts/workspace-config.mjs', 'scripts/workspace-actions.mjs', 'scripts/workspace-tools.mjs', 'scripts/workspace-compose.mjs', 'scripts/integrate-workspace.mjs', 'assets/package-version.json', 'assets/workspace.yaml.template', 'vendor/js-yaml.mjs']) if (!names.includes(required)) fail('bootstrap_invalid');
  let version; try { version = JSON.parse(bundle.files.find(file => file.path === 'assets/package-version.json').content); } catch { fail('bootstrap_invalid'); }
  if (version.version !== bundle.compose_version || version.name !== 'workspace-compose' || !/^\d{4}\.\d{2}\.\d{2}\.\d+$/.test(version.version)) fail('bootstrap_invalid');
  for (const file of bundle.files.filter(item => item.path.startsWith('scripts/'))) {
    for (const match of file.content.matchAll(/(?:^|\n)\s*import\s+(?:[^;]*?\s+from\s+)?["']([^"']+)["']/g)) {
      const specifier = match[1];
      if (specifier.startsWith('node:')) continue;
      const target = path.posix.normalize(path.posix.join(path.posix.dirname(file.path), specifier));
      if (!specifier.startsWith('.') || !names.includes(target)) fail('bootstrap_incomplete');
    }
  }
  if (!bundle.files.find(file => file.path === 'scripts/workspace-compose.mjs').content.includes('--personal-identity') && !(compareVersion(bundle.compose_version, '2026.10.19.1') >= 0 && bundle.files.find(file => file.path === 'scripts/workspace-config.mjs').content.includes('workspace-yaml-personal-identity-not-allowed') && bundle.files.find(file => file.path === 'scripts/workspace-compose.mjs').content.includes('project-personal-for-all-repositories'))) fail('bootstrap_unsupported');
  return bundle;
}
export async function unpackBootstrap(root, metadata, bytes) {
  const bundle = validateBootstrapCapsule(metadata, bytes);
  const relative = `.workspace-compose/seeyon/agents/bootstrap/${metadata.sha256}`;
  for (const file of bundle.files) {
    const destination = `${relative}/${file.path}`, target = await safePath(root, destination, { missing: true });
    try { if (digest(await readText(root, destination, 4 * 1024 * 1024)) !== file.sha256) fail('bootstrap_invalid'); }
    catch (error) {
      if (error.code !== 'ENOENT') throw error;
      await fs.mkdir(path.dirname(target), { recursive: true, mode: 0o700 });
      await safePath(root, destination, { missing: true });
      await fs.writeFile(target, file.content, { flag: 'wx', mode: 0o600 });
    }
  }
  return { directory: await safePath(root, relative), version: bundle.compose_version, files: bundle.files, sha256: metadata.sha256 };
}
const COMPOSE_MANIFEST = '.workspace-compose/seeyon/agents/compose-installation.json';
function composeOwnedPath(relative) {
  for (const directory of ['.agents/skills', ...CLIENT_SKILL_ROOTS]) {
    const prefix = `${directory}/workspace-compose/`;
    if (relative.startsWith(prefix) && bootstrapFilePath(relative.slice(prefix.length))) return true;
  }
  return false;
}

async function configuredSkillAliases(info) {
  const clients = info.snapshot.integration?.clients;
  if (!Array.isArray(clients) || !clients.length) fail('workspace_not_ready');
  const report = await optionalJSON(info.root, '.workspace-compose/integration-report.json', 2 * 1024 * 1024);
  // Previously approved custom capsules may not publish an adapter report.
  if (report === null) {
    const aliases = new Set(clients.filter(client => LEGACY_COPY_CLIENTS.has(client)).map(client => `.${client}/skills`));
    // Include existing WorkBuddy destinations even if the report was removed
    // from an installed workspace. Older custom capsules might provide neither.
    if (clients.includes('workbuddy')) {
      for (const alias of ['.workbuddy/skills', '.codebuddy/skills']) {
        try { await fs.lstat(path.join(info.root, alias)); aliases.add(alias); }
        catch (error) { if (error.code !== 'ENOENT') throw error; }
      }
    }
    return aliases;
  }
  if (!Array.isArray(report.clients)) fail('workspace_not_ready');
  const aliases = new Set();
  for (const client of clients) {
    const adapter = report.clients.find(entry => entry?.client === client);
    if (!adapter || (adapter.extraSkillAliases !== undefined && !Array.isArray(adapter.extraSkillAliases))) fail('workspace_not_ready');
    for (const alias of [adapter.skillAlias, ...(adapter.extraSkillAliases || [])]) {
      if (alias == null) continue;
      if (!CLIENT_SKILL_ROOTS.has(alias)) fail('unsafe_path');
      aliases.add(alias);
    }
  }
  return aliases;
}
async function composeOwnership(root, productLine) {
  const saved = await optionalJSON(root, COMPOSE_MANIFEST, MAX_BYTES);
  if (saved) {
    if (saved.format !== 'seeyon.workspace-compose-installation/v1' || saved.product_line !== productLine || !HASH.test(saved.bootstrap_sha256 || '') || !/^\d{4}\.\d{2}\.\d{2}\.\d+$/.test(saved.compose_version || '') || !saved.owned || typeof saved.owned !== 'object' || Array.isArray(saved.owned) || Object.entries(saved.owned).some(([relative, sha]) => !composeOwnedPath(relative) || !HASH.test(sha))) fail('bootstrap_ownership_invalid');
    return saved;
  }
  const relative = '.workspace-compose/seeyon/agents/operations';
  let entries; try { entries = await fs.readdir(await safePath(root, relative), { withFileTypes: true }); } catch (error) { if (error.code === 'ENOENT') return { owned: {} }; throw error; }
  // Migrate only this workspace's completed worker journals. Equal user files
  // without a recorded owner never grant permission to replace a local skill.
  if (entries.length > 2000) fail('bootstrap_ownership_invalid');
  const candidates = [];
  for (const entry of entries) {
    if (!entry.isFile() || !ID.test(entry.name.replace(/\.json$/, '')) || !entry.name.endsWith('.json')) continue;
    const state = await readJSON(root, `${relative}/${entry.name}`, MAX_BYTES);
    if (state.format !== 'seeyon.agent-install-state/v1' || state.stage !== 'complete' || state.product_line !== productLine || !state.owned) continue;
    const owned = Object.fromEntries(Object.entries(state.owned).filter(([name, hash]) => composeOwnedPath(name) && HASH.test(hash)));
    if (!owned['.agents/skills/workspace-compose/SKILL.md']) continue;
    candidates.push({ owned, modified: (await fs.stat(path.join(root, relative, entry.name))).mtimeMs });
  }
  candidates.sort((a, b) => b.modified - a.modified);
  if (!candidates.length) return { owned: {} };
  const version = await readJSON(root, '.agents/skills/workspace-compose/assets/package-version.json');
  return { owned: candidates[0].owned, compose_version: version.version, legacy_journal: true };
}
async function rootDirectory(requestedRoot, create = false) {
  if (!validRoot(requestedRoot)) fail('workspace_missing');
  if (create) await fs.mkdir(requestedRoot, { recursive: true, mode: 0o700 });
  let stat; try { stat = await fs.lstat(requestedRoot); } catch { fail('workspace_missing'); }
  if (!stat.isDirectory() || stat.isSymbolicLink()) fail('unsafe_path');
  const root = await fs.realpath(requestedRoot);
  if (root === path.parse(root).root || root === await fs.realpath(os.homedir())) fail('unsafe_path');
  return root;
}
export async function inspectWorkspace(requestedRoot, { run = runCommand } = {}) {
  const root = await rootDirectory(requestedRoot);
  const yaml = await readText(root, 'workspace.yaml', 2 * 1024 * 1024);
  const snapshot = await readJSON(root, '.workspace-compose/config-snapshot.json', 2 * 1024 * 1024);
  if (snapshot.workspaceYamlSha256 !== digest(yaml)) fail('configuration_changed');
  if (!SLUG.test(snapshot.productLine || '')) fail('workspace_not_ready');
  const version = await readJSON(root, '.workspace-compose/assets/package-version.json');
  if (!/^\d{4}\.\d{1,2}\.\d{1,2}\.\d+$/.test(version.version || '')) fail('version_incompatible');
  for (const name of CORE) await readText(root, `.agents/skills/${name}/SKILL.md`);
  if (Number(process.versions.node.split('.')[0]) < 18 || (await run('git', ['--version'], { cwd: root, timeout: 5000 })).status !== 0) fail('dependency_missing');
  return { root, productLine: snapshot.productLine, composeVersion: version.version, snapshot };
}
async function preflightAccess(root, run) {
  const relative = `.workspace-compose/seeyon/agents/write-probe-${randomUUID()}`;
  const file = await safePath(root, relative, { missing: true });
  await fs.mkdir(path.dirname(file), { recursive: true, mode: 0o700 });
  try { await fs.writeFile(file, 'probe', { flag: 'wx', mode: 0o600 }); if (await fs.readFile(file, 'utf8') !== 'probe') fail('filesystem_permission_required'); }
  finally { await fs.unlink(file).catch(error => { if (error.code !== 'ENOENT') throw error; }); }
  if ((await run(process.execPath, ['--version'], { cwd: root, timeout: 5000 })).status !== 0) fail('dependency_missing');
}
export async function prepareWorkspace(operation, p, { bootstrap, bootstrapBytes, credentials, credentialsConsumed = async () => {}, run = runCommand, report = async () => {} } = {}) {
  const selection = operation.selection;
  if (!ID.test(operation.id) || selection.full_access !== true || selection.product_line !== p.requirements.product_line) fail('product_incompatible');
  const root = await rootDirectory(selection.local_root, selection.install_mode !== 'existing');
  const statePath = `.workspace-compose/seeyon/agents/operations/${operation.id}.json`;
  // Hash journals include every client copy and can exceed the content limit
  // for one skill file while remaining inside the bounded operation envelope.
  let state = await optionalJSON(root, statePath, MAX_BYTES);
  if (state && (state.operation_id !== operation.id || state.product_line !== selection.product_line || state.package_sha256 !== operation.packageSHA256)) fail('file_conflict');
  if (state?.bootstrap_sha256 && state.bootstrap_sha256 !== bootstrap?.sha256) fail('bootstrap_pin_changed');
  let hasConfig = false; try { await readText(root, 'workspace.yaml', 2 * 1024 * 1024); hasConfig = true; } catch (error) { if (error.code !== 'ENOENT') throw error; }
  if (!state) {
    if (selection.install_mode === 'existing' && !hasConfig) fail('workspace_missing');
    if (selection.install_mode === 'new' && hasConfig) fail('file_conflict');
    if (!hasConfig && (await fs.readdir(root)).length) fail('file_conflict');
    state = { format: 'seeyon.agent-install-state/v1', operation_id: operation.id, product_line: selection.product_line, package_sha256: operation.packageSHA256, created_empty: !hasConfig, stage: 'prepare', owned: {} };
    await writeJSON(root, statePath, state);
  }
  const releaseLock = await acquireWorkspaceLock(root, operation.id);
  try {
  await report('preflight'); await preflightAccess(root, run);
  await report('bootstrap'); const trusted = await unpackBootstrap(root, bootstrap, bootstrapBytes);
  if (compareVersion(trusted.version, p.requirements.compose_version) < 0) fail('version_incompatible');
  const previousCompose = await composeOwnership(root, selection.product_line);
  if (previousCompose.compose_version && compareVersion(trusted.version, previousCompose.compose_version) < 0) fail('bootstrap_downgrade_not_allowed');
  state.bootstrap_sha256 = trusted.sha256; state.bootstrap_version = trusted.version;
  await writeJSON(root, statePath, state);
  const script = name => path.join(trusted.directory, 'scripts', name);
  const composeScript = trusted.files.find(file => file.path === 'scripts/workspace-compose.mjs').content;
  const configScript = trusted.files.find(file => file.path === 'scripts/workspace-config.mjs').content;
  const sourcePolicyArgs = composeScript.includes('--allow-missing-source') && configScript.includes('--allow-missing-source')
    ? ['--allow-missing-source'] : [];
  await report('prepare');
  if (hasConfig) {
    const checked = await commandJSON(run, script('workspace-config.mjs'), ['compile', '--workspace', root, '--bootstrap', '--dry-run', ...sourcePolicyArgs], { cwd: root }, 'workspace_prepare_failed');
    if (checked.status !== 'checked') fail('workspace_prepare_failed');
    if (checked.productLine !== selection.product_line) fail('product_incompatible');
  } else {
    const prepared = await commandJSON(run, script('workspace-config.mjs'), ['prepare', '--workspace', root, '--product-line', selection.product_line], { cwd: root }, 'workspace_prepare_failed');
    if (!['prepared', 'preserved'].includes(prepared.status)) fail('workspace_prepare_failed');
  }
  await report('configure');
  if (credentials) {
    const configured = await commandJSON(run, script('workspace-tools.mjs'), ['configure', '--workspace', root, '--input', '-'], { cwd: root, input: JSON.stringify({ gitlab: credentials }) }, 'project_credentials_required');
    if (configured.status !== 'configured') fail('project_credentials_required');
    await credentialsConsumed();
  } else {
    const existing = await commandJSON(run, script('workspace-tools.mjs'), ['check', '--workspace', root], { cwd: root }, 'project_credentials_required');
    if (existing.status !== 'configured') fail('project_credentials_required');
  }
  await report('compose');
  const onFailure = async details => {
    const relative = `.workspace-compose/seeyon/agents/operations/${operation.id}.diagnostic.json`;
    await writeJSON(root, relative, { ...safeDiagnostic(details), hint: 'Review this local report, correct the reported prerequisite, and retry the same operation. Preserve configuration, selection and product binding.' });
    return relative;
  };
  const composeArgs = ['compose', '--workspace', root, ...sourcePolicyArgs];
  if (composeScript.includes('--personal-identity')) composeArgs.push('--personal-identity');
  if (operation.context.provider === 'cursor' && composeScript.includes('--multica-managed-cursor-mcp')) {
    composeArgs.push('--multica-managed-cursor-mcp');
  }
  const composed = await commandJSON(run, script('workspace-actions.mjs'), composeArgs, { cwd: root, timeout: 4 * 60 * 60 * 1000, onFailure }, 'workspace_compose_failed');
  if (composed.status !== 'complete') fail('workspace_compose_failed');
  const info = await inspectWorkspace(root, { run });
  if (info.productLine !== selection.product_line || info.composeVersion !== trusted.version) fail('version_incompatible');
  return { ...info, trusted, state, statePath, releaseLock, previousCompose, allowMissingSource: sourcePolicyArgs.length > 0 };
  } catch (error) { await releaseLock(error); throw error; }
}

function portableText(value, root) { return String(value || '').split(root).join('${WORKSPACE}').split(root.replaceAll('\\', '/')).join('${WORKSPACE}'); }
async function installedTreeHash(root, relative) {
  const hash = createHash('sha256'); let bytes = 0;
  async function walk(source, suffix) {
    const file = await safePath(root, source), stat = await fs.lstat(file);
    if (stat.isDirectory()) { hash.update(`dir:${suffix}\0`); for (const name of (await fs.readdir(file)).sort()) await walk(`${source}/${name}`, `${suffix}/${name}`); }
    else { const content = await readBytes(root, source, 4 * 1024 * 1024); bytes += content.length; if (bytes > 32 * 1024 * 1024) fail('unsafe_path'); hash.update(`file:${suffix}\0`); hash.update(content); }
  }
  await walk(relative, ''); return hash.digest('hex');
}
async function addFile(files, root, source, destination, exclusions, name) {
  if (!allowedPath(destination)) {
    exclusions.push({ name, path: destination, reason: 'unsupported_skill_content' });
    return;
  }
  if (imagePath(destination)) {
    const bytes = await readBytes(root, source, MAX_IMAGE);
    const file = { path: destination, encoding: 'base64', content: bytes.toString('base64'), sha256: digest(bytes) };
    fileBytes(file); files.push(file);
  } else {
    const content = await readText(root, source);
    files.push({ path: destination, content, sha256: digest(content) });
  }
  if (files.length > 200 || files.reduce((sum, file) => sum + Buffer.byteLength(file.content), 0) > MAX_BYTES) fail('unsafe_path');
}
async function matchesRuntimeBuiltin(root, relative, name, baselines) {
  if (!Array.isArray(baselines)) return false;
  const baseline = baselines.find(item => item?.source === 'builtin' && item.name === name);
  if (!baseline?.files || typeof baseline.files !== 'object' || Array.isArray(baseline.files)) return false;
  return matchesSkillFiles(root, relative, name, baseline.files);
}
async function matchesSkillFiles(root, relative, name, hashes) {
  const expected = new Map(Object.entries(hashes));
  if (!expected.size || expected.size > 200 || !expected.has('SKILL.md') || [...expected].some(([file, hash]) => !allowedPath(`skills/${name}/${file}`) || typeof hash !== 'string' || !HASH.test(hash))) return false;
  const seen = new Set();
  async function walk(suffix = '') {
    for (const item of await fs.readdir(await safePath(root, `${relative}${suffix ? `/${suffix}` : ''}`), { withFileTypes: true })) {
      const file = suffix ? `${suffix}/${item.name}` : item.name;
      if (item.isSymbolicLink()) return false;
      if (item.isDirectory()) {
        if (![...expected.keys()].some(key => key.startsWith(`${file}/`)) || !await walk(file)) return false;
      } else if (!item.isFile() || !expected.has(file) || digest(await readBytes(root, `${relative}/${file}`, MAX_FILE)) !== expected.get(file)) return false;
      else seen.add(file);
    }
    return true;
  }
  // Any uncertainty preserves the existing export/review behavior; never omit
  // personal content based on a name prefix, partial match, or read failure.
  try { return await walk() && seen.size === expected.size; } catch { return false; }
}
export function reusableRules(original) {
  const begin = '<!-- BEGIN MULTICA-RUNTIME (auto-managed; do not edit) -->', end = '<!-- END MULTICA-RUNTIME -->';
  let rules = original.replace(/<!-- workspace-compose:(platform|workflow):start -->[\s\S]*?<!-- workspace-compose:\1:end -->/g, '').replace(/<!-- CODEGRAPH_START -->[\s\S]*?<!-- CODEGRAPH_END -->/g, '');
  rules = rules.replace(/<!-- BEGIN MULTICA-RUNTIME \(auto-managed; do not edit\) -->[\s\S]*?<!-- END MULTICA-RUNTIME -->/g, '').replace(/^<!-- MULTICA-RUNTIME original-boundary: [^\r\n]* -->[\r\n]*/gm, '');
  if (rules.includes(begin) || rules.includes(end) || rules.includes('<!-- MULTICA-RUNTIME original-boundary:')) fail('workspace_rules_unknown');
  return rules.trim();
}
// The filename stays the source identity across edits. Recheck the opened
// inode and its directory before accepting bytes from a concurrently changing workspace.
async function originalExperience(root, relative, before) {
  const source = await safePath(root, relative);
  const handle = await fs.open(source, constants.O_RDONLY | (constants.O_NOFOLLOW || 0));
  const same = current => current.isFile() && current.dev === before.dev && current.ino === before.ino &&
    current.nlink === 1 && current.size === before.size && current.ctimeMs === before.ctimeMs;
  try {
    if (!same(await handle.stat())) fail('configuration_changed');
    const bytes = Buffer.alloc(before.size + 1);
    let offset = 0;
    while (offset < bytes.length) {
      const { bytesRead } = await handle.read(bytes, offset, bytes.length - offset, offset);
      if (!bytesRead) break;
      offset += bytesRead;
    }
    if (offset !== before.size || !same(await handle.stat()) || !same(await fs.lstat(await safePath(root, relative)))) fail('configuration_changed');
    if (bytes.subarray(0, offset).includes(0)) fail('unsafe_path');
    try { return new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes.subarray(0, offset)); }
    catch { fail('unsafe_path'); }
  } finally { await handle.close(); }
}
async function exportDraftUnlocked(operation, { run = runCommand, runtimeBuiltins = [] } = {}) {
  if (!ID.test(operation.id)) fail('invalid_arguments');
  const selection = operation.selection, info = await inspectWorkspace(selection.local_root, { run });
  const files = [], exclusions = [];
  const marker = await readJSON(info.root, '.agents/skills/.ai-toolkit-core-install.json');
  if (!Array.isArray(marker.skills)) fail('workspace_not_ready');
  if (selection.rule_extensions) {
    const original = await readText(info.root, 'AGENTS.md');
    const rules = reusableRules(original);
    if (rules) { const content = portableText(rules, info.root); files.push({ path: 'profile/rules.md', content, sha256: digest(content) }); }
  }
  if (selection.personal_skills) {
    for (const file of operation.context.platform_files || []) files.push(structuredClone(file));
    const dir = await safePath(info.root, '.agents/skills');
    for (const entry of await fs.readdir(dir, { withFileTypes: true })) {
      if (entry.isSymbolicLink()) { exclusions.push({ name: entry.name, reason: 'linked_skill_requires_local_copy' }); continue; }
      if (!entry.isDirectory() || !SLUG.test(entry.name)) continue;
      const platformPrefix = `skills/${entry.name}/`;
      const platformFiles = (operation.context.platform_files || []).filter(file => file.path.startsWith(platformPrefix));
      if (platformFiles.length) {
        const hashes = Object.fromEntries(platformFiles.map(file => [file.path.slice(platformPrefix.length), file.sha256]));
        if (!await matchesSkillFiles(info.root, `.agents/skills/${entry.name}`, entry.name, hashes)) fail('source_skill_workspace_conflict');
        exclusions.push({ name: entry.name, reason: 'platform_binding_already_exported' });
        continue;
      }
      if (entry.name === 'workspace-compose') { exclusions.push({ name: entry.name, reason: 'trusted_compose_baseline_excluded' }); continue; }
      if (CORE.includes(entry.name) || marker.skills.includes(entry.name)) {
        let current;
        try { current = await installedTreeHash(info.root, `.agents/skills/${entry.name}`); } catch { /* Excluded baselines are never copied, including unreadable ones. */ }
        exclusions.push({ name: entry.name, reason: current === undefined ? 'managed_skill_requires_local_review' : marker.hashes?.[entry.name] === current ? 'managed_baseline_excluded' : 'modified_managed_skill_requires_personal_delta' });
        continue;
      }
      if (await matchesRuntimeBuiltin(info.root, `.agents/skills/${entry.name}`, entry.name, runtimeBuiltins)) {
        exclusions.push({ name: entry.name, reason: 'runtime_builtin_excluded' });
        continue;
      }
      await readText(info.root, `.agents/skills/${entry.name}/SKILL.md`);
      async function walk(relative) {
        for (const item of await fs.readdir(await safePath(info.root, relative), { withFileTypes: true })) {
          const child = `${relative}/${item.name}`;
          if (item.isSymbolicLink()) fail('unsafe_path');
          if (item.isDirectory()) {
            if (!item.name.startsWith('.') && !['node_modules', 'dist', 'build', 'target', '__pycache__'].includes(item.name)) await walk(child);
            else exclusions.push({ name: entry.name, path: child.replace(/^\.agents\//, ''), reason: 'unsupported_skill_content' });
          } else if (item.isFile()) await addFile(files, info.root, child, child.replace(/^\.agents\//, ''), exclusions, entry.name);
          else exclusions.push({ name: entry.name, path: child.replace(/^\.agents\//, ''), reason: 'unsupported_skill_content' });
        }
      }
      await walk(`.agents/skills/${entry.name}`);
    }
  }
  const memoryPaths = [];
  if (['entries', 'distill'].includes(selection.memory_mode)) {
    let directory;
    try { directory = await safePath(info.root, '.memory/entries'); }
    catch (error) { if (error.code !== 'ENOENT') throw error; }
    if (directory) {
      let bytes = 0, count = 0;
      const opened = await fs.lstat(directory);
      if (!opened.isDirectory()) fail('unsafe_path');
      const entries = await fs.opendir(directory);
      for await (const entry of entries) {
        if (!entry.name.endsWith('.md')) continue;
        if (!entry.isFile() || !portablePath(entry.name)) fail('unsafe_path');
        const relative = `.memory/entries/${entry.name}`;
        const stat = await fs.lstat(await safePath(info.root, relative));
        count++;
        bytes += stat.size;
        if (count > MAX_LOCAL_EXPERIENCES || stat.size > 32 * 1024 || bytes > MAX_BYTES) fail('memory_export_limit');
        if (stat.nlink !== 1) fail('unsafe_path');
        if (selection.memory_mode === 'distill') memoryPaths.push(path.join(directory, entry.name));
        else {
          const content = await originalExperience(info.root, relative, stat);
          if (!content.trim()) { exclusions.push({ name: digest(entry.name), reason: 'empty_memory_entry' }); continue; }
          assertPublic(content);
          const sourceKey = digest(JSON.stringify([selection.runtime_id, info.root, entry.name]));
          files.push({ path: `knowledge/entries/${sourceKey}.md`, content, sha256: digest(content) });
        }
      }
      const current = await fs.lstat(await safePath(info.root, '.memory/entries'));
      if (current.dev !== opened.dev || current.ino !== opened.ino || current.mtimeMs !== opened.mtimeMs) fail('configuration_changed');
    }
  }
  const blueprint = structuredClone(operation.context.blueprint);
  for (const key of ['instructions', 'description']) blueprint[key] = portableText(blueprint[key], info.root);
  for (const starter of blueprint.conversation_starters || []) { starter.label = portableText(starter.label, info.root); starter.prompt = portableText(starter.prompt, info.root); }
  const p = { format: files.some(file => file.encoding === 'base64') ? IMAGE_FORMAT : FORMAT, agent: blueprint, requirements: { product_line: info.productLine, compose_version: info.composeVersion, node_major: 18, platforms: [process.platform], providers: [operation.context.provider] }, files };
  validatePackage(p);
  const relative = `.workspace-compose/seeyon/agents/${operation.id}`;
  await writeJSON(info.root, `${relative}/draft.json`, p);
  await writeJSON(info.root, `${relative}/local-review.json`, { memory_count: memoryPaths.length, exclusions });
  return { staging: await safePath(info.root, relative), memoryPaths, needsDistillation: selection.memory_mode === 'distill' && memoryPaths.length > 0, package: p, info, exclusions };
}
export async function exportDraft(operation, options = {}) {
  const root = await rootDirectory(operation.selection.local_root);
  const release = await acquireWorkspaceLock(root, operation.id);
  try { return await exportDraftUnlocked(operation, options); } finally { await release(); }
}
async function finishDraftUnlocked(operation, { run = runCommand } = {}) {
  const info = await inspectWorkspace(operation.selection.local_root, { run });
  const relative = `.workspace-compose/seeyon/agents/${operation.id}`;
  const p = await readJSON(info.root, `${relative}/draft.json`, MAX_BYTES);
  const review = await readJSON(info.root, `${relative}/local-review.json`);
  // Never publish a silently truncated skill. The publisher can remove the
  // whole skill from the draft, or fix its source and prepare again.
  if ((review.exclusions || []).some(item => item.reason === 'unsupported_skill_content' && p.files.some(file => file.path.startsWith(`skills/${item.name}/`)))) fail('incomplete_skill_export');
  if (operation.selection.memory_mode === 'distill' && review.memory_count > 0) {
    let content; try { content = await readText(info.root, `${relative}/experience.md`, 32 * 1024); } catch (error) { if (error.code === 'ENOENT') fail('memory_review_required'); throw error; }
    for (const heading of ['Applicability', 'Procedure', 'Verification', 'Limits']) if (!new RegExp(`^#{1,3} ${heading}\\s*\\n\\S`, 'm').test(content)) fail('memory_review_required');
    p.files = p.files.filter(file => file.path !== 'knowledge/experience.md');
    p.files.push({ path: 'knowledge/experience.md', content, sha256: digest(content) });
  }
  return validatePackage(p);
}
export async function finishDraft(operation, options = {}) {
  const root = await rootDirectory(operation.selection.local_root);
  const release = await acquireWorkspaceLock(root, operation.id);
  try { return await finishDraftUnlocked(operation, options); } finally { await release(); }
}

export function installPath(id, name) { return name.startsWith('skills/') ? `.agents/${name}` : `.agents/seeyon/agents/${id}/${path.posix.basename(name)}`; }
function guidanceFile(id, p) {
  const content = `# Installed agent guidance\n\nRead the workspace root AGENTS.md first and preserve its shared rules.\n${p.files.filter(file => !file.path.startsWith('skills/')).map(file => `\nRead \`${installPath(id, file.path)}\` for this agent's relevant reusable guidance.`).join('')}\n\nPersonal skills are installed in .agents/skills; use the configured client adapter when required.\n`;
  return { relative: `.agents/seeyon/agents/${id}/AGENTS.md`, content, sha256: digest(content) };
}
async function previousOwnership(info, operation, previousPackage, previousSHA) {
  const previousID = operation.context.previous_operation_id;
  if (!operation.selection.target_agent_id) return {};
  if (!ID.test(previousID || '') || !HASH.test(previousSHA || '') || !previousPackage) fail('previous_installation_required');
  validatePackage(previousPackage);
  const previous = await readJSON(info.root, `.workspace-compose/seeyon/agents/operations/${previousID}.json`, MAX_BYTES);
  if (previous.operation_id !== previousID || previous.stage !== 'complete' || previous.package_sha256 !== previousSHA || previous.product_line !== info.productLine || !previous.owned) fail('previous_installation_required');
  const permitted = new Map(previousPackage.files.map(file => [installPath(previousID, file.path), file.sha256]));
  const guide = guidanceFile(previousID, previousPackage); permitted.set(guide.relative, guide.sha256);
  for (const file of previousPackage.files.filter(file => file.path.startsWith('skills/'))) {
    for (const alias of CLIENT_SKILL_ROOTS) permitted.set(`${alias}/${file.path.slice('skills/'.length)}`, file.sha256);
  }
  return Object.fromEntries(Object.entries(previous.owned).filter(([relative, sha]) => permitted.get(relative) === sha));
}
export async function protectMemoryFiles(root, run = runCommand) {
  const relative = '.agents/multica/memory/.gitignore';
  const target = await safePath(root, relative, { missing: true });
  await fs.mkdir(path.dirname(target), { recursive: true, mode: 0o700 });
  await safePath(root, relative, { missing: true });
  const tracked = await run('git', ['-C', root, 'ls-files', '-z', '--', '.agents/multica/memory'], { cwd: root });
  if (tracked.status === 0 && tracked.stdout?.length) fail('file_conflict');
  if (tracked.status !== 0 && tracked.status !== 128) fail('workspace_not_ready');
  let previous = null;
  try { previous = await readText(root, relative); } catch (error) { if (error.code !== 'ENOENT') throw error; }
  const block = '# Multica private Agent memory\n*\n';
  if (previous?.endsWith(block)) return;
  const content = (previous || '') + (previous && !previous.endsWith('\n') ? '\n' : '') + block;
  if (previous === null) { await fs.writeFile(target, content, { flag: 'wx', mode: 0o600 }); return; }
  const temporary = `${relative}.${randomUUID()}.tmp`;
  const temporaryPath = await safePath(root, temporary, { missing: true });
  try {
    await fs.writeFile(temporaryPath, content, { flag: 'wx', mode: 0o600 });
    if (await readText(root, relative) !== previous) fail('file_conflict');
    await fs.rename(temporaryPath, target);
  } finally { await fs.unlink(temporaryPath).catch(error => { if (error.code !== 'ENOENT') throw error; }); }
}

// 1024 published entries, 100 active installer entries, index and two manifests.
const MAX_INSTALL_MEMORY_FILES = 1024 + 100 + 3;
export function memoryMaterialization(operation, files) {
  const bundle = operation.context?.memory_bundle;
  if (!bundle) { if (files.length) fail('invalid_memory'); return []; }
  if (!ID.test(bundle.agent_id || '') || !ID.test(bundle.task_id || '') || !Array.isArray(files) || files.length > MAX_INSTALL_MEMORY_FILES || files.length < 2) fail('invalid_memory');
  const base = `.agents/multica/memory/${bundle.agent_id}/`, run = `runs/${bundle.task_id}/`;
  let size = 0;
  return files.map(file => {
    if (typeof file.path !== 'string' || !file.path.startsWith(base) || typeof file.content !== 'string' || !HASH.test(file.sha256 || '') || digest(file.content) !== file.sha256) fail('invalid_memory');
    const relative = file.path.slice(base.length), name = relative.startsWith(run) ? relative.slice(run.length) : '';
    const parts = name.split('/');
    if (relative !== 'manifest.json' && name !== 'index.md' && name !== 'manifest.json' && !(parts.length === 2 && ['rules', 'experiences'].includes(parts[0]) && parts[1].endsWith('.md') && ID.test(parts[1].slice(0, -3)))) fail('unsafe_path');
    size += Buffer.byteLength(file.content);
    if (size > 8 * 1024 * 1024) fail('invalid_memory');
    return { relative: file.path, content: file.content, sha256: file.sha256, memory: true };
  });
}
async function materializationPlan(info, operation, p, priorOwned = {}, memoryFiles = []) {
  const plan = p.files.map(file => ({ relative: installPath(operation.id, file.path), content: fileBytes(file), sha256: file.sha256 }));
  plan.push(guidanceFile(operation.id, p));
  for (const item of memoryMaterialization(operation, memoryFiles)) {
    const currentPath = `.agents/multica/memory/${operation.context.memory_bundle.agent_id}/manifest.json`;
    if (operation.selection.target_agent_id && item.relative === currentPath) {
      try { await readBytes(info.root, item.relative, 512 * 1024); continue; }
      catch (error) { if (error.code !== 'ENOENT') throw error; }
    }
    plan.push(item);
  }
  const discoverable = [...p.files.filter(file => file.path.startsWith('skills/')).map(file => ({ ...file, bootstrap: false })), ...info.trusted.files.map(file => ({ ...file, path: `skills/workspace-compose/${file.path}`, bootstrap: true }))];
  plan.push(...discoverable.filter(file => file.bootstrap).map(file => ({ relative: `.agents/${file.path}`, content: file.content, sha256: file.sha256, bootstrap: true })));
  for (const alias of await configuredSkillAliases(info)) {
    const directory = path.join(info.root, alias); const stat = await fs.lstat(directory);
    if (stat.isSymbolicLink()) { if (await fs.realpath(directory) !== await fs.realpath(path.join(info.root, '.agents/skills'))) fail('unsafe_path'); continue; }
    if (!stat.isDirectory()) fail('unsafe_path');
    for (const file of discoverable) {
      const parts = file.path.split('/'), skillDirectory = path.join(directory, parts[1]);
      try { const skillStat = await fs.lstat(skillDirectory); if (skillStat.isSymbolicLink()) { if (await fs.realpath(skillDirectory) !== await fs.realpath(path.join(info.root, '.agents/skills', parts[1]))) fail('unsafe_path'); continue; } } catch (error) { if (error.code !== 'ENOENT') throw error; }
      plan.push({ relative: `${alias}/${file.path.slice('skills/'.length)}`, content: file.bootstrap ? file.content : fileBytes(file), sha256: file.sha256, bootstrap: file.bootstrap });
    }
  }
  assertNoCollisions(plan.map(item => item.relative));
  for (const item of plan) {
    item.destination = await safePath(info.root, item.relative, { missing: true });
    try {
      const current = digest(await readBytes(info.root, item.relative, MAX_IMAGE)); item.existing = true;
      if (current !== item.sha256) { if (priorOwned[item.relative] !== current) fail('file_conflict'); item.priorHash = current; }
      else if (priorOwned[item.relative] === current) item.inheritOwnership = true;
      const intent = info.state.pending_writes?.[item.relative];
      if (current === item.sha256 && intent?.sha256 === item.sha256 && (intent.before === null || priorOwned[item.relative] === intent.before)) item.recoverOwnership = true;
    }
    catch (error) { if (error.code !== 'ENOENT') throw error; item.existing = false; }
  }
  const removals = [];
  for (const [relative, sha256] of Object.entries(priorOwned)) {
    // Prior immutable instruction files stay available to runs that started
    // before registration switches the Agent to the new operation's guidance.
    if (relative.startsWith('.agents/seeyon/agents/')) continue;
    if (plan.some(item => item.relative === relative)) continue;
    try { if (digest(await readBytes(info.root, relative, MAX_IMAGE)) !== sha256) fail('file_conflict'); removals.push({ relative, sha256 }); }
    catch (error) { if (error.code !== 'ENOENT') throw error; }
  }
  return { planned: plan, removals };
}
export async function captureWorkspaceSnapshot(info, doctor, p) {
  const skills = [], repositories = [];
  const marker = await readJSON(info.root, '.agents/skills/.ai-toolkit-core-install.json');
  for (const entry of await fs.readdir(await safePath(info.root, '.agents/skills'), { withFileTypes: true })) {
    if (!entry.isDirectory() || !SLUG.test(entry.name)) continue;
    let content; try { content = await readText(info.root, `.agents/skills/${entry.name}/SKILL.md`); } catch { continue; }
    skills.push({ name: entry.name, sha256: digest(content), origin: p.files.some(f => f.path.startsWith(`skills/${entry.name}/`)) ? 'package' : (marker.skills?.includes(entry.name) || entry.name === 'workspace-compose' ? 'baseline' : 'local') });
  }
  for (const repo of doctor.repositories) {
    if (!portablePath(repo.path)) fail('invalid_workspace_snapshot');
    if (repo.status === 'source-unavailable') {
      repositories.push({ path: repo.path, role: repo.role, status: repo.status, branch: '', commit: '', source_available: false, index: 'not-applicable' });
      continue;
    }
    const remote = repo.status === 'remote-index';
    const item = { path: repo.path, role: repo.role, status: repo.status, branch: repo.branch || '', commit: repo.head || '', source_available: !remote, index: repo.index || 'not-applicable' };
    if (remote) {
      const metadata = await readJSON(info.root, `${repo.path}/.codegraph/remote.json`);
      if (metadata.branch !== repo.branch || metadata.commit !== repo.head || metadata.generation !== repo.generation || !HASH.test(metadata.sha256 || '')) fail('invalid_workspace_snapshot');
      Object.assign(item, { generation: metadata.generation, service: metadata.service, sha256: metadata.sha256, reason: metadata.acquisition_reason });
    }
    repositories.push(item);
  }
  return { schema_version: 1, captured_at: info.state.completed_at, skills, repositories, clients: info.snapshot.integration?.clients || [], checks: doctor.checks.map(c => ({ name: c.name, status: c.status })) };
}

export async function installPackage(operation, p, sha, options = {}) {
  validatePackage(p);
  if (!HASH.test(sha || '')) fail('unsafe_path');
  if (!p.requirements.platforms.includes(process.platform) || !p.requirements.providers.includes(operation.context.provider)) fail('platform_incompatible');
  if (Number(process.versions.node.split('.')[0]) < p.requirements.node_major) fail('version_incompatible');
  if (operation.selection.target_agent_id && operation.selection.install_mode !== 'existing') fail('previous_installation_required');
  const run = options.run || runCommand, report = options.report || (async () => {});
  const info = await prepareWorkspace({ ...operation, packageSHA256: sha }, p, options);
  let failure;
  try {
  if (operation.context?.memory_bundle) await protectMemoryFiles(info.root, run);
  const priorOwned = { ...info.previousCompose.owned, ...await previousOwnership(info, operation, options.previousPackage, options.previousSHA) };
  const { planned, removals } = await materializationPlan(info, operation, p, priorOwned, options.memoryFiles || []);
  await report('materialize');
  // Journal only hashes and owned relative paths. Replayed operations never overwrite changed files.
  info.state.planned = Object.fromEntries(planned.map(item => [item.relative, item.sha256])); info.state.stage = 'materialize';
  info.state.pending_writes ||= {};
  await writeJSON(info.root, info.statePath, info.state);
  for (const item of planned) {
    if (options.signal?.aborted) fail('execution_stop_unverified');
    if (item.priorHash) {
      info.state.pending_writes[item.relative] = { before: item.priorHash, sha256: item.sha256 };
      await writeJSON(info.root, info.statePath, info.state);
      if (digest(await readBytes(info.root, item.relative, MAX_IMAGE)) !== item.priorHash) fail('file_conflict');
      const temporary = `${item.relative}.${randomUUID()}.tmp`, target = await safePath(info.root, temporary, { missing: true });
      try {
        await fs.writeFile(target, item.content, { flag: 'wx', mode: 0o600 });
        if (digest(await readBytes(info.root, item.relative, MAX_IMAGE)) !== item.priorHash) fail('file_conflict');
        await fs.rename(target, item.destination);
      } finally { await fs.unlink(target).catch(error => { if (error.code !== 'ENOENT') throw error; }); }
      await options.afterMaterialize?.(item.relative);
      info.state.owned[item.relative] = item.sha256;
      delete info.state.pending_writes[item.relative];
      await writeJSON(info.root, info.statePath, info.state);
    }
    if (!item.existing) {
      info.state.pending_writes[item.relative] = { before: null, sha256: item.sha256 };
      await writeJSON(info.root, info.statePath, info.state);
      await fs.mkdir(path.dirname(item.destination), { recursive: true, mode: 0o700 });
      await safePath(info.root, item.relative, { missing: true });
      try { await fs.writeFile(item.destination, item.content, { flag: 'wx', mode: 0o600 }); }
      catch (error) { if (error.code !== 'EEXIST' || digest(await readBytes(info.root, item.relative, MAX_IMAGE)) !== item.sha256) throw error; }
      await options.afterMaterialize?.(item.relative);
      info.state.owned[item.relative] = item.sha256;
      delete info.state.pending_writes[item.relative];
      await writeJSON(info.root, info.statePath, info.state);
    }
    if (digest(await readBytes(info.root, item.relative, MAX_IMAGE)) !== item.sha256) fail('file_conflict');
    if (item.inheritOwnership || item.recoverOwnership) { info.state.owned[item.relative] = item.sha256; delete info.state.pending_writes[item.relative]; }
  }
  for (const item of removals) {
    if (options.signal?.aborted) fail('execution_stop_unverified');
    if (digest(await readBytes(info.root, item.relative, MAX_IMAGE)) !== item.sha256) fail('file_conflict');
    await fs.unlink(await safePath(info.root, item.relative));
  }
  await report('doctor');
  const doctor = await commandJSON(run, path.join(info.trusted.directory, 'scripts/workspace-actions.mjs'), ['doctor', '--workspace', info.root], { cwd: info.root }, 'workspace_doctor_failed');
  if (doctor.status !== 'checks-passed' || !Array.isArray(doctor.checks) || !doctor.checks.length || doctor.checks.some(check => check.status !== 'pass') || !Array.isArray(doctor.repositories) || !doctor.repositories.every(repo => acceptedCheckout(repo, info.allowMissingSource))) fail('workspace_doctor_failed');
  const final = await inspectWorkspace(info.root, { run });
  if (final.productLine !== p.requirements.product_line || final.composeVersion !== info.composeVersion) fail('configuration_changed');
  const materialized = {}, bootstrapFiles = {}, memoryFiles = {};
  for (const item of planned) { const current = digest(await readBytes(info.root, item.relative, MAX_IMAGE)); if (current !== item.sha256) fail('file_conflict'); (item.memory ? memoryFiles : item.bootstrap ? bootstrapFiles : materialized)[item.relative] = current; }
  info.state.stage = 'complete'; info.state.completed_at ||= new Date().toISOString(); await writeJSON(info.root, info.statePath, info.state);
  const composeOwned = { ...info.previousCompose.owned, ...Object.fromEntries(Object.entries(info.state.owned).filter(([relative]) => composeOwnedPath(relative))) };
  for (const item of removals) if (composeOwnedPath(item.relative)) delete composeOwned[item.relative];
  await writeJSON(info.root, COMPOSE_MANIFEST, { format: 'seeyon.workspace-compose-installation/v1', product_line: info.productLine, operation_id: operation.id, bootstrap_sha256: info.trusted.sha256, compose_version: info.trusted.version, files: bootstrapFiles, owned: composeOwned });
  const snapshot = await captureWorkspaceSnapshot(info, doctor, p);
  return { format: 'seeyon.agent-installation/v2', ...(operation.context.memory_bundle ? { memory_files: memoryFiles } : {}), snapshot, operation_id: operation.id, package_sha256: sha, requested_root: operation.selection.local_root, resolved_root: info.root, platform: process.platform, product_line: info.productLine, compose_version: info.composeVersion, files: Object.fromEntries(p.files.map(file => [installPath(operation.id, file.path), file.sha256])), materialized_files: materialized, bootstrap_sha256: info.trusted.sha256, bootstrap_files: bootstrapFiles, workspace_status: 'ready', execution_permissions: 'full_access', doctor: { status: 'passed', checks: doctor.checks.length } };
  } catch (error) { failure = error; throw error; }
  finally { await info.releaseLock(failure); }
}

function acceptedCheckout(repo, allowMissingSource) {
  if (!repo || typeof repo !== 'object') return false;
  if (repo.status === 'existing') return true;
  if (repo.role !== 'code' || repo.sourceAvailable !== false) return false;
  if (repo.status === 'source-unavailable') return allowMissingSource;
  return repo.status === 'remote-index' && repo.branch && /^[a-f0-9]{40,64}$/.test(repo.head || '') && repo.generation;
}

export function connection(env = process.env) {
  const token = env.MULTICA_TOKEN; if (!token?.startsWith('mat_')) fail('task_identity_required');
  let server; try { server = new URL(env.MULTICA_SERVER_URL); server.protocol = server.protocol === 'wss:' ? 'https:' : server.protocol === 'ws:' ? 'http:' : server.protocol; } catch { fail('server_not_configured'); }
  if (!['http:', 'https:'].includes(server.protocol) || server.username || server.password) fail('server_not_configured');
  return { server, token };
}
export async function requestBytes(url, { server, token, fetcher = fetch, body, limit = MAX_BYTES } = {}) {
  const target = new URL(url, server);
  if (target.origin !== server.origin || !target.pathname.startsWith('/api/seeyon/agents/') || target.username || target.password || target.hash) fail('unsafe_request');
  const response = await fetcher(target, { method: body === undefined ? 'GET' : 'POST', redirect: 'error', headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, ...(body === undefined ? {} : { body: JSON.stringify(body) }), signal: AbortSignal.timeout(30000) });
  const chunks = []; let size = 0;
  for await (const chunk of response.body) { size += chunk.length; if (size > (response.ok ? limit : 64 * 1024)) fail('unsafe_response'); chunks.push(Buffer.from(chunk)); }
  const bytes = Buffer.concat(chunks);
  if (!response.ok) {
    let value; try { value = JSON.parse(bytes.toString('utf8')); } catch { /* Error pages are not safe diagnostics. */ }
    const code = API_ERROR_CODES.has(value?.code) ? value.code : `server_http_${response.status}`;
    const findings = (Array.isArray(value?.findings) ? value.findings : []).slice(0, 200).filter(item => item && FINDING_CODES.has(item.code) && !scanText(item.path) && (allowedPath(item.path) || item.path === 'file.path' || /^(?:agent|requirements)\.[a-z_]+$/.test(item.path || ''))).map(({ path: field, code: finding }) => ({ path: field, code: finding }));
    throw Object.assign(new Error(code), { safeCode: code, safeDetails: { http_status: response.status, code, ...(findings.length ? { findings } : {}) } });
  }
  return bytes;
}
// Reports are idempotent for an operation attempt. Retry transport failures,
// never authorization, cancellation or state conflicts.
export async function retryReport(send, { wait = delay, signal } = {}) {
  const backoff = [500, 1500, 3000];
  for (let attempt = 0; ; attempt++) {
    if (signal?.aborted) throw signal.reason || Object.assign(new Error('execution_stop_unverified'), { safeCode: 'execution_stop_unverified' });
    try { return await send(); } catch (error) {
      const status = error.safeDetails?.http_status;
      const transient = status === 408 || status === 429 || status >= 500 && status <= 599 || !error.safeCode && (error instanceof TypeError || ['TimeoutError', 'AbortError'].includes(error.name) || ['ECONNRESET', 'ECONNREFUSED', 'ETIMEDOUT'].includes(error.code));
      if (!transient) throw error;
      if (attempt >= backoff.length) fail('operation_connection_lost');
      await wait(backoff[attempt], undefined, { signal });
    }
  }
}
export async function main(argv = process.argv.slice(2), dependencies = {}) {
  const [id, phase = 'prepare'] = argv;
  if (!ID.test(id || '') || !['prepare', 'finish'].includes(phase)) fail('invalid_arguments');
  const conn = connection(dependencies.env || process.env);
  const request = async (suffix, body) => {
    const bytes = await requestBytes(`/api/seeyon/agents/operations/${id}${suffix}`, { ...conn, fetcher: dependencies.fetcher, body, limit: suffix === '/payload' ? 6 * MAX_BYTES : suffix === '/report' ? 2 * MAX_BYTES + MAX_FILE : MAX_BYTES });
    try { return JSON.parse(bytes.toString('utf8')); } catch { fail('invalid_server_response'); }
  };
  const controller = new AbortController(); let heartbeat, stage = 'prepare', heartbeatPending = false, heartbeatTask;
  const sendReport = body => retryReport(() => request('/report', body), { signal: controller.signal, wait: dependencies.wait });
  const stopHeartbeat = async () => { clearInterval(heartbeat); heartbeat = undefined; await heartbeatTask; };
  const complete = async body => {
    // Drain any in-flight heartbeat before the server enters installed/terminal.
    await stopHeartbeat();
    return sendReport(body);
  };
  let operation;
  const run = (command, args, options) => (dependencies.run || runCommand)(command, args, { ...options, signal: controller.signal });
  try {
    const payload = await request('/payload'); operation = payload.operation;
    if (operation?.id !== id) fail('invalid_plan');
    const report = next => { stage = next; if (controller.signal.aborted) fail('execution_stop_unverified'); return sendReport({ status: 'running', stage }); };
    heartbeat = setInterval(() => {
      if (heartbeatPending) return; heartbeatPending = true;
      heartbeatTask = sendReport({ status: 'running', stage }).catch(error => controller.abort(error)).finally(() => { heartbeatPending = false; });
    }, dependencies.heartbeatIntervalMs || 3000); heartbeat.unref();
    if (operation.kind === 'install') {
      const bytes = Buffer.from(payload.package_base64, 'base64');
      if (bytes.length > MAX_BYTES || digest(bytes) !== payload.package_sha256) fail('unsafe_path');
      const p = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes)); validatePackage(p);
      let previousPackage;
      if (operation.selection.target_agent_id) {
        const previousBytes = Buffer.from(payload.previous_package_base64 || '', 'base64');
        if (previousBytes.length > MAX_BYTES || digest(previousBytes) !== payload.previous_package_sha256) fail('previous_installation_required');
        previousPackage = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(previousBytes)); validatePackage(previousPackage);
      }
      const bootstrapBytes = await requestBytes(payload.bootstrap?.url, { ...conn, fetcher: dependencies.fetcher, limit: MAX_BOOTSTRAP });
      const credentialResponse = await request('/credentials');
      const receipt = await installPackage(operation, p, payload.package_sha256, { run, bootstrap: payload.bootstrap, bootstrapBytes, credentials: credentialResponse.gitlab, credentialsConsumed: () => request('/credentials/consumed', {}), report, signal: controller.signal, previousPackage, previousSHA: payload.previous_package_sha256, memoryFiles: payload.memory_files || [] });
      const result = await complete({ status: 'completed', receipt });
      return { state: result.state, agentId: result.agent_id || null, errorCode: result.error_code || null };
    }
    if (phase === 'prepare') {
      await report('prepare'); const result = await exportDraft(operation, { run, runtimeBuiltins: payload.runtime_builtin_skills });
      return { state: 'local_draft_ready', staging: result.staging, memoryPaths: result.memoryPaths, needsDistillation: result.needsDistillation, exclusions: result.exclusions, fileCount: result.package.files.length, next: `If needsDistillation is false, run finish directly; the deterministic worker already copied selected local experience entries. For legacy distillation, review draft.json and exclusions. Any unsupported_skill_content blocks finish while that skill remains in the draft: remove the entire affected skill from the draft or correct its source and prepare again; never edit local-review.json to bypass this check. Do not quote raw memory or credentials in chat/report. Reading memory with the selected model follows that provider's ordinary tool/data path; only curated knowledge belongs in the public package. Write experience.md with Applicability, Procedure, Verification and Limits headings when requested, then run this worker with ${id} finish.` };
    }
    await report('preflight');
    const draft = await finishDraft(operation, { run });
    const result = await complete({ status: 'completed', draft });
    return { state: result.state, fileCount: draft.files.length };
  } catch (error) {
    await stopHeartbeat();
    const code = controller.signal.aborted && controller.signal.reason?.safeCode || error.safeCode || ({ EACCES: 'filesystem_permission_required', EPERM: 'filesystem_permission_required', ENOENT: 'source_file_missing', ENOTDIR: 'filesystem_path_conflict', EISDIR: 'filesystem_path_conflict', ENOSPC: 'disk_space_required', ELOOP: 'unsafe_path', ENAMETOOLONG: 'unsafe_path' }[error.code]) || 'local_operation_failed';
    let localDiagnostic = error.localDiagnostic;
    if (!localDiagnostic && operation?.id === id && validRoot(operation.selection?.local_root)) {
      try {
        const root = await rootDirectory(operation.selection.local_root);
        localDiagnostic = `.workspace-compose/seeyon/agents/operations/${id}.diagnostic.json`;
        await writeJSON(root, localDiagnostic, { stage, code, ...(error.safeDetails || {}), hint: code === 'incomplete_skill_export' ? 'Read local-review.json beside the export draft for every omitted path. Remove the entire affected skill from draft.json, or correct the source and run prepare again. Never remove review findings to bypass the check.' : code === 'operation_connection_lost' ? 'Report retries were exhausted. Restore the connection, inspect the operation state and retry explicitly if needed; preserve the workspace and journal.' : 'Review the safe field findings or missing prerequisite, preserve the source and operation journal, then retry after correction.' });
      } catch { localDiagnostic = undefined; }
    }
    const missing = code === error.safeCode ? error.missingRepositories : undefined;
    const conflicts = code === error.safeCode ? error.workspaceConflicts : undefined;
    const failure = { status: 'failed', error_code: code, ...(missing?.length ? { missing_repositories: missing } : {}),
      ...(conflicts?.length ? { workspace_conflicts: conflicts } : {}) };
    try { await retryReport(() => request('/report', failure), { wait: dependencies.wait }); } catch {}
    throw Object.assign(new Error(code), { safeCode: code, safeDetails: error.safeDetails, localDiagnostic });
  } finally { await stopHeartbeat(); }
}
if (await isMainModule()) {
  main().then(result => console.log(JSON.stringify(result))).catch(error => { console.error(JSON.stringify({ status: 'failed', code: error.safeCode || 'local_operation_failed', ...(error.localDiagnostic ? { localDiagnostic: error.localDiagnostic } : {}) })); process.exitCode = 1; });
}
