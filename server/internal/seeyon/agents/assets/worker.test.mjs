import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { pathToFileURL } from 'node:url';
import { execFileSync } from 'node:child_process';
import { protectMemoryFiles, reusableRules, memoryMaterialization, captureWorkspaceSnapshot, acquireWorkspaceLock, allowedPath, cleanEnvironment, digest, exportDraft, finishDraft, fileBytes, installPackage, prepareWorkspace, main, requestBytes, retryReport, runCommand, safePath, scanText, unpackBootstrap, validateBootstrapCapsule, validatePackage, validRoot } from './worker.mjs';



const CORE = ['spec', 'coding', 'review', 'debugging', 'code-commit', 'archive'];
const opID = '00000000-0000-4000-8000-000000000001';
const bootstrapBytes = await fs.readFile(new URL('./workspace-compose.bootstrap.json', import.meta.url));
const capsule = JSON.parse(bootstrapBytes);
const nextComposeVersion = offset => {
  const parts = capsule.compose_version.split('.');
  parts[3] = String(Number(parts[3]) + offset);
  return parts.join('.');
};
const bootstrap = { format: capsule.format, compose_version: capsule.compose_version, sha256: digest(bootstrapBytes), url: '/api/seeyon/agents/bootstrap/workspace-compose.skill' };
const credentials = { server: 'https://gitlab.example.invalid', user: 'fixture-user', token: 'FIXTURE_PRIVATE_IDENTITY' };
const file = (name, content) => ({ path: name, content, sha256: digest(content) });
function versionedBootstrap(version) {
  const next = structuredClone(capsule); next.compose_version = version;
  for (const entry of next.files) {
    if (entry.path === 'assets/package-version.json') entry.content = JSON.stringify({ schemaVersion: 1, name: 'workspace-compose', version });
    if (entry.path === 'SKILL.md') entry.content += `\nFixture release ${version}.\n`;
    entry.sha256 = digest(entry.content);
  }
  const bytes = Buffer.from(JSON.stringify(next));
  return { bootstrap: { ...bootstrap, compose_version: version, sha256: digest(bytes) }, bootstrapBytes: bytes };
}
function pkg() { return { format: 'seeyon.agent-package/v1', agent: { description: 'Fixture agent', instructions: 'Review the selected code.', recommended_provider: 'codex', conversation_starters: [] }, requirements: { product_line: 'v8', compose_version: capsule.compose_version, node_major: 18, platforms: ['darwin', 'linux', 'win32'], providers: ['codex'] }, files: [file('skills/personal-check/SKILL.md', '---\nname: personal-check\ndescription: Check requested changes.\n---\nReview scope and tests.\n'), file('profile/rules.md', 'Keep changes bounded.\n')] }; }
function operation(root, overrides = {}) { return { id: opID, owner_id: '00000000-0000-4000-8000-000000000010', workspace_id: '00000000-0000-4000-8000-000000000020', kind: 'install', selection: { local_root: root, install_mode: 'new', product_line: 'v8', full_access: true, name: 'Fixture agent', workspace_id: '00000000-0000-4000-8000-000000000020', runtime_id: '00000000-0000-4000-8000-000000000030', helper_agent_id: '00000000-0000-4000-8000-000000000040', request_key: opID }, context: { provider: 'codex' }, ...overrides }; }
async function temp(t) { const root = await fs.realpath(await fs.mkdtemp(path.join(os.tmpdir(), 'plaza-worker-'))); t.after(() => fs.rm(root, { recursive: true, force: true })); return root; }
async function write(root, relative, content) { const target = path.join(root, relative); await fs.mkdir(path.dirname(target), { recursive: true }); await fs.writeFile(target, typeof content === 'string' ? content : JSON.stringify(content)); }



test('export excludes only exact complete runtime builtin trees and retains personal variants', async t => {
  const root = await temp(t), yaml = 'unit export workspace\n';
  await write(root, 'workspace.yaml', yaml);
  await write(root, '.workspace-compose/config-snapshot.json', { workspaceYamlSha256: digest(yaml), productLine: 'v8' });
  await write(root, '.workspace-compose/assets/package-version.json', { version: capsule.compose_version });
  await write(root, '.agents/skills/.ai-toolkit-core-install.json', { skills: CORE });
  for (const name of CORE) await write(root, `.agents/skills/${name}/SKILL.md`, `---\nname: ${name}\ndescription: Managed fixture\n---\nKeep this baseline.\n`);
  const builtinFiles = [];
  const builtinRoot = new URL('../../../service/builtin_skills/multica-platform/', import.meta.url);
  async function readBuiltin(relative = '') {
    for (const entry of await fs.readdir(new URL(relative, builtinRoot), { withFileTypes: true })) {
      const child = `${relative}${entry.name}`;
      if (entry.isDirectory()) await readBuiltin(`${child}/`);
      else builtinFiles.push(file(child, await fs.readFile(new URL(child, builtinRoot), 'utf8')));
    }
  }
  await readBuiltin(); assert.equal(builtinFiles.length, 9);
  for (const item of builtinFiles) await write(root, `.agents/skills/multica-platform/${item.path}`, item.content);
  const runtimeBuiltins = [{ source: 'builtin', name: 'multica-platform', files: Object.fromEntries(builtinFiles.map(item => [item.path, item.sha256])) }];
  const op = operation(root, { kind: 'export', context: { provider: 'claude', blueprint: pkg().agent } });
  op.selection.personal_skills = true;
  const settings = { run: async () => ({ status: 0 }), runtimeBuiltins };
  const exact = await exportDraft(op, settings);
  assert.ok(!exact.package.files.some(item => item.path.startsWith('skills/multica-platform/')));
  assert.ok(exact.exclusions.some(item => item.name === 'multica-platform' && item.reason === 'runtime_builtin_excluded'));
  assert.ok(CORE.every(name => exact.exclusions.some(item => item.name === name && item.reason === 'modified_managed_skill_requires_personal_delta')));

  // A retained extra file makes this a different tree, including dotfiles that
  // ordinary capability export might otherwise omit.
  await write(root, '.agents/skills/multica-platform/personal.md', 'Personal addition.\n');
  const extra = await exportDraft(op, settings);
  assert.ok(extra.package.files.some(item => item.path === 'skills/multica-platform/personal.md'));
  assert.ok(!extra.exclusions.some(item => item.reason === 'runtime_builtin_excluded'));
  await fs.unlink(path.join(root, '.agents/skills/multica-platform/personal.md'));
  await write(root, '.agents/skills/multica-platform/.local-note.md', 'Keep this tree for review.\n');
  const hiddenExtra = await exportDraft(op, settings);
  assert.ok(hiddenExtra.package.files.some(item => item.path === 'skills/multica-platform/SKILL.md'));
  assert.ok(!hiddenExtra.exclusions.some(item => item.reason === 'runtime_builtin_excluded'));
  assert.ok(hiddenExtra.exclusions.some(item => item.path === 'skills/multica-platform/.local-note.md' && item.reason === 'unsupported_skill_content'));
  await assert.rejects(finishDraft(op, settings), /incomplete_skill_export/);
  const removed = structuredClone(hiddenExtra.package); removed.files = [];
  await write(root, `.workspace-compose/seeyon/agents/${opID}/draft.json`, removed);
  assert.deepEqual((await finishDraft(op, settings)).files, []);
  await fs.unlink(path.join(root, '.agents/skills/multica-platform/.local-note.md'));
  await write(root, '.agents/skills/multica-platform/assets/icon.svg', 'not a text resource');
  await write(root, '.agents/skills/multica-platform/.private/note.md', 'Private fixture');
  await write(root, '.agents/skills/multica-platform/yarn.lock', 'Fixture lock');
  const partial = await exportDraft(op, settings);
  for (const suffix of ['assets/icon.svg', '.private', 'yarn.lock']) assert.ok(partial.exclusions.some(item => item.path === `skills/multica-platform/${suffix}`));
  await assert.rejects(finishDraft(op, settings), /incomplete_skill_export/);
  for (const suffix of ['assets', '.private', 'yarn.lock']) await fs.rm(path.join(root, '.agents/skills/multica-platform', suffix), { recursive: true });
  assert.equal(allowedPath('skills/example/package-lock.json'), true);
  assert.equal(allowedPath('skills/example/pnpm-lock.yaml'), true);

  await write(root, '.agents/skills/multica-platform/SKILL.md', '---\nname: multica-platform\ndescription: My own skill\n---\nPersonal implementation.\n');
  await write(root, '.agents/skills/multica-personal/SKILL.md', '---\nname: multica-personal\ndescription: Personal skill\n---\nKeep my work.\n');
  const personal = await exportDraft(op, settings);
  assert.ok(personal.package.files.some(item => item.path === 'skills/multica-platform/SKILL.md' && item.content.includes('Personal implementation')));
  assert.ok(personal.package.files.some(item => item.path === 'skills/multica-personal/SKILL.md'));

  for (const item of builtinFiles) await write(root, `.agents/skills/multica-platform/${item.path}`, item.content);
  const unknown = await exportDraft(op, { run: settings.run });
  assert.ok(unknown.package.files.some(item => item.path === 'skills/multica-platform/SKILL.md'));
  // Exercise the HTTP entrypoint too: only its authenticated server payload
  // supplies baseline hashes, never the employee's operation metadata.
  const viaHTTP = await main([opID, 'prepare'], { run: settings.run, env: { MULTICA_SERVER_URL: 'https://instance.example.test', MULTICA_TOKEN: 'mat_unit_test' }, fetcher: async url => {
    if (url.pathname.endsWith('/payload')) return Response.json({ operation: op, runtime_builtin_skills: runtimeBuiltins });
    if (url.pathname.endsWith('/report')) return Response.json({ state: 'running' });
    throw new Error('unexpected unit endpoint');
  } });
  assert.ok(viaHTTP.exclusions.some(item => item.name === 'multica-platform' && item.reason === 'runtime_builtin_excluded'));
  for (const [status, expectedCalls, code] of [[503, 4, 'operation_connection_lost'], [403, 1, 'server_http_403']]) {
    let reports = 0, aborted = false;
    await assert.rejects(main([opID, 'prepare'], {
      heartbeatIntervalMs: 5, wait: async () => {},
      env: { MULTICA_SERVER_URL: 'https://instance.example.test', MULTICA_TOKEN: 'mat_unit_test' },
      run: async (_cmd, _args, options) => {
        await new Promise(resolve => {
          const timer = setTimeout(resolve, 1000);
          const stopped = () => { aborted = true; clearTimeout(timer); resolve(); };
          if (options.signal.aborted) stopped(); else options.signal.addEventListener('abort', stopped, { once: true });
        });
        return { status: aborted ? 1 : 0 };
      },
      fetcher: async (url, options) => {
        if (url.pathname.endsWith('/payload')) return Response.json({ operation: op });
        if (url.pathname.endsWith('/report')) {
          const body = JSON.parse(options.body);
          if (body.status === 'failed') return Response.json({ state: 'failed' });
          if (++reports > 1) return Response.json({}, { status });
          return Response.json({ state: 'running' });
        }
        throw new Error('unexpected request');
      },
    }), error => error.safeCode === code);
    assert.equal(aborted, true); assert.equal(reports, expectedCalls + 1);
  }
});

// The integration fixture executes canonical prepare/configure/compose/setup/
// doctor. Only repository acquisition is replaced with local git init, and the
// toolkit source contains synthetic skills. It never executes an Agent CLI.
async function realComposeFixture(t, { clients = ['codex', 'claude'], windowsAdapters = false, beforeIntegration, omitAdapterReport = false, codeRepositories = [], unavailableOrigins = new Set() } = {}) {
  const source = process.env.WORKSPACE_TOOLKIT_SOURCE;
  if (!source) { t.skip('Set WORKSPACE_TOOLKIT_SOURCE to the local canonical toolkit for offline composition integration'); return null; }
  const root = await temp(t), calls = [];
  const git = (cwd, ...args) => execFileSync('git', ['-C', cwd, ...args], { stdio: 'pipe', env: { ...process.env, GIT_CONFIG_GLOBAL: os.devNull, GIT_CONFIG_NOSYSTEM: '1' } });
  async function seedToolkit(destination) {
    for (const name of ['setup.js', 'scripts/product-skills.cjs', 'skills/product-skills.json']) await write(destination, name, await fs.readFile(path.join(source, name), 'utf8'));
    for (const name of [...CORE, 'prd-spec', 'prd-spec-auto', 'prd-spec-to-html', 'software-docs', 'grill-me', 'design-system-professional']) await write(destination, `skills/${name}/SKILL.md`, `---\nname: ${name}\ndescription: Fixture ${name}\n---\nRead ../WORKFLOW.md\n`);
    for (const name of ['WORKFLOW.md', 'WORKFLOW-DETAILS.md', 'TEMPLATE-STANDARD.md']) await write(destination, `skills/${name}`, '# Fixture shared guide\n');
    await write(destination, 'skills/.best-practices/v8/STACK-CHECK-LIST.md', '# Fixture practices\n');
    await write(destination, 'skills/coding/.best-practices/STACK-CHECK-LIST.md', '# Fixture practice entry\n');
    await write(destination, 'skills/code-commit/references/config-template.json', { gitlab: { server: 'https://example.invalid', token: '' } });
    await write(destination, 'skills/test/v8/fixture-test/SKILL.md', '---\nname: fixture-test\ndescription: Fixture testing\n---\nLocal checks only.\n');
  }
  const run = async (command, args, options = {}) => {
    calls.push({ command, args, hasInput: Boolean(options.input), environment: cleanEnvironment(options.env || process.env) });
    const script = args[0], action = args[1];
    if (typeof script === 'string' && script.endsWith('workspace-actions.mjs') && action === 'compose') {
      const module = await import(pathToFileURL(path.join(path.dirname(script), 'workspace-compose.mjs')).href);
      let operations;
      if (windowsAdapters || beforeIntegration) {
        const integration = await import(pathToFileURL(path.join(path.dirname(script), 'integrate-workspace.mjs')).href);
        operations = { integrate: async options => {
          await beforeIntegration?.();
          if (!windowsAdapters || process.platform === 'win32') return integration.runIntegration(options);
          const platform = Object.getOwnPropertyDescriptor(process, 'platform');
          Object.defineProperty(process, 'platform', { ...platform, value: 'win32' });
          try { return integration.runIntegration(options); }
          finally { Object.defineProperty(process, 'platform', platform); }
        } };
      }
      const result = await module.composeWorkspace(root, { personalIdentity: true, multicaManagedCursorMcp: args.includes('--multica-managed-cursor-mcp'), allowMissingSource: args.includes('--allow-missing-source'), operations, runner: async (binary, argv) => {
        assert.equal(binary, 'git');
        if (argv.includes('ls-remote')) return {status:0,stdout:`${'a'.repeat(40)}\trefs/heads/v8\n`};
        if (argv.includes('config')) {
          assert.equal(argv[0], '-C');
          assert.ok(path.relative(root, argv[1]) && !path.relative(root, argv[1]).startsWith('..'));
          assert.deepEqual(argv.slice(-4), ['config', '--local', 'core.longpaths', 'true']);
          git(argv[1], 'config', '--local', 'core.longpaths', 'true');
          assert.equal(git(argv[1], 'config', '--local', '--get', 'core.longpaths').toString().trim(), 'true');
          return { status: 0 };
        }
        assert.ok(argv.includes('clone'));
        assert.ok(!JSON.stringify(argv).includes(credentials.token));
        if (unavailableOrigins.has(argv.at(-2))) return { status: 128, stderr: 'remote: The project you were looking for could not be found or you do not have permission to view it.' };
        const destination = argv.at(-1); await fs.mkdir(destination, { recursive: true }); git(destination, 'init', '-q'); git(destination, 'remote', 'add', 'origin', argv.at(-2));
        if (path.basename(destination) === 'platform-meta') {
          await write(root, 'platform-meta/repos.yaml', { repos: codeRepositories });
          await write(root, 'platform-meta/fabric.yaml', '[]\n');
          await write(root, 'platform-meta/capability-map.yaml', '{}\n');
          await write(root, 'platform-meta/AGENTS.md', '# Fixture platform rules\n');
        }
        if (path.basename(destination) === 'ai-toolkit-core') await seedToolkit(destination);
        if (path.basename(destination) === 'design-system') {
          git(destination,'checkout','-b','v8');
          for (const name of ['index.md','anatomy.md','tokens.md']) await write(destination,`docs/design-system/${name}`,'# Fixture design\n');
        }
        if (codeRepositories.some(repo => repo.gitlab_url === argv.at(-2))) {
          await write(destination, 'README.md', '# Fixture source\n');
          git(destination, 'add', 'README.md');
          git(destination, '-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', 'commit', '-qm', 'Seed source');
        }
        return { status: 0 };
      } });
      assert.equal(result.status, 'complete', JSON.stringify(result));
      if (omitAdapterReport) await fs.rm(path.join(root, '.workspace-compose/integration-report.json'));
      return { status: 0, stdout: JSON.stringify(result) };
    }
    const result = await runCommand(command, args, options);
    if (typeof script === 'string' && script.endsWith('workspace-config.mjs') && action === 'prepare' && result.status === 0) {
      const module = await import(pathToFileURL(script).href), state = module.readWorkspaceConfig(root);
      // Fixture-only configuration: no npm, MCP, network or actual CodeGraph.
      state.config.toolkit.install_cli = false; state.config.toolkit.clients = clients;
      if (state.config.codegraph) state.config.codegraph.install_target = 'none';
      await write(root, 'workspace.yaml', state.config);
    }
    return result;
  };
  return { root, calls, run, options: { bootstrap, bootstrapBytes, credentials, run } };
}

test('skill credential references survive validation while embedded passwords are rejected', () => {
  const p = pkg();
  const script = 'skills/personal-check/login.js';
  p.files.push(file(script, "const password = String(process.env.LOGIN_PASSWORD || '');"),
    file('skills/personal-check/example.md', 'Example: {"password":"<登录密码>"}'));
  assert.equal(validatePackage(p), p);
  p.files.push(file('skills/personal-check/login.py', 'password = os.getenv("LOGIN_PASSWORD", "fixture-secret")'));
  assert.throws(() => validatePackage(p), /private_content_detected/);
});

test('portable paths reject traversal, Windows devices, controls and cross-OS absolute roots', () => {
  for (const name of ['skills/a/SKILL.md', 'profile/rules.md', 'knowledge/experience.md']) assert.equal(allowedPath(name), true);
  for (const name of ['../x.md', 'skills/a/CON.txt', 'skills/a/COM¹.md', 'skills/a/x\x01.md', 'skills/a/x\\y.md', 'skills/a/.env', 'skills/a/x.md ', 'C:/Users/a/file.md']) assert.equal(allowedPath(name), false, name);
  assert.equal(validRoot('C:\\work\\agent', 'win32'), true); assert.equal(validRoot('\\\\host\\share\\agent', 'win32'), true);
  assert.equal(validRoot('C:\\work\\agent', 'linux'), false); assert.equal(validRoot('/', 'linux'), false);
});
test('secret checks reject metadata, bare assignments and weak placeholder lookalikes', () => {
  for (const text of ['GITLAB_TOKEN=actual-test-value', 'password: "myexamplepassword"', 'password: "$uperSecret123"', 'Bearer abcdefghijklmnopqrstuvwxyz', '/home/alice/private']) assert.ok(scanText(text));
  for (const text of ['Use $GITLAB_TOKEN', 'token: "${GITLAB_TOKEN}"', 'token = process.env.GITLAB_TOKEN;']) assert.equal(scanText(text), '');
  const p = pkg(); p.agent.recommended_model = 'Bearer abcdefghijklmnopqrstuvwxyz'; assert.throws(() => validatePackage(p), /private_content_detected/);
});
test('bootstrap is clean, version pinned and hash checked before writing', async t => {
  const root = await temp(t); assert.ok(!capsule.files.some(entry => entry.path === 'assets/workspace.yaml' || entry.path.includes('.seeyon-ai/')));
  await assert.rejects(unpackBootstrap(root, { ...bootstrap, sha256: 'a'.repeat(64) }, bootstrapBytes), /bootstrap_invalid/);
  assert.deepEqual(await fs.readdir(root), []);
  const result = await unpackBootstrap(root, bootstrap, bootstrapBytes); assert.equal(result.version, capsule.compose_version);
  await write(root, path.relative(root, path.join(result.directory, 'scripts/workspace-config.mjs')), '// changed');
  await assert.rejects(unpackBootstrap(root, bootstrap, bootstrapBytes), /bootstrap_invalid/);
});
test('network helper rejects cross-origin secret forwarding and redirects', async () => {
  let called = false; const server = new URL('https://instance.example.invalid');
  await assert.rejects(requestBytes('https://other.invalid/api/seeyon/agents/x', { server, token: 'mat_fixture', fetcher: async () => { called = true; } }), /unsafe_request/); assert.equal(called, false);
  await requestBytes('/api/seeyon/agents/x', { server, token: 'mat_fixture', fetcher: async (_url, options) => { assert.equal(options.redirect, 'error'); return new Response('{}'); } });
  const clean = cleanEnvironment({ HOME: '/keep', PATH: '/bin', MULTICA_TOKEN: 'mat_fixture', GITLAB_TOKEN: 'secret', NODE_OPTIONS: '--require exploit' }); assert.deepEqual(clean, { HOME: '/keep', PATH: '/bin', AI_REVIEW_SKILL_USAGE_DISABLED: '1' });
});
test('links, hardlinks and live/orphan installation locks fail closed', async t => {
  const root = await temp(t), outside = await temp(t); await write(outside, 'secret.txt', 'fixture'); await fs.symlink(outside, path.join(root, 'escape'));
  await assert.rejects(safePath(root, 'escape/secret.txt'), /unsafe_path/);
  const release = await acquireWorkspaceLock(root, opID); await assert.rejects(acquireWorkspaceLock(root, opID), /workspace_locked/); await release();
  const retain = await acquireWorkspaceLock(root, opID); await retain({ safeCode: 'execution_stop_unverified' }); await assert.rejects(acquireWorkspaceLock(root, opID), /workspace_locked/);
});
test('new workspace executes real canonical compose/setup/doctor and resumable materialization', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const p = pkg(), op = operation(f.root), sha = digest(JSON.stringify(p)); let consumed = 0;
  const receipt = await installPackage(op, p, sha, { ...f.options, credentialsConsumed: async () => { consumed++; } });
  if (process.env.AGENT_PLAZA_CONTRACT_OUTPUT) {
    const sample = { operation: structuredClone(op), package: p, package_sha256: sha, package_base64: Buffer.from(JSON.stringify(p)).toString('base64'), receipt: structuredClone(receipt), bootstrap };
    sample.operation.selection.local_root = '/tmp/plaza-worker-contract'; sample.receipt.requested_root = '/tmp/plaza-worker-contract'; sample.receipt.resolved_root = '/tmp/plaza-worker-contract';
    const destination = path.resolve(process.env.AGENT_PLAZA_CONTRACT_OUTPUT); await fs.mkdir(path.dirname(destination), { recursive: true }); await fs.writeFile(destination, `${JSON.stringify(sample, null, 2)}\n`);
  }
  assert.equal(receipt.workspace_status, 'ready'); assert.ok(receipt.doctor.checks > 10); assert.equal(receipt.doctor.status, 'passed'); assert.equal(consumed, 1);
  for (const [relative, hash] of Object.entries(receipt.materialized_files)) assert.equal(digest(await fs.readFile(path.join(f.root, relative))), hash);
  assert.equal(await fs.readFile(path.join(f.root, '.claude/skills/personal-check/SKILL.md'), 'utf8'), p.files[0].content);
  assert.match(await fs.readFile(path.join(f.root, 'CLAUDE.md'), 'utf8'), /@AGENTS.md/);
  const saved = JSON.parse(await fs.readFile(path.join(f.root, '.seeyon-ai/config.json'))); assert.equal(saved.gitlab.token, credentials.token);
  assert.ok(!JSON.stringify(f.calls).includes(credentials.token)); assert.ok(!JSON.stringify(receipt).includes(credentials.token));
  const again = await installPackage(op, p, sha, { ...f.options, credentials: null }); assert.deepEqual(again, receipt);
});
test('Plaza assembles available source and retries skipped source on the next install', async t => {
  const codeRepositories = [
    { path: 'available', gitlab_url: 'https://gitlab.example.invalid/fixture/available.git' },
    { path: 'unavailable', gitlab_url: 'https://gitlab.example.invalid/fixture/unavailable.git' },
  ];
  const unavailableOrigins = new Set([codeRepositories[1].gitlab_url]);
  const f = await realComposeFixture(t, { codeRepositories, unavailableOrigins }); if (!f) return;
  const p = pkg(), sha = digest(JSON.stringify(p));
  const first = await installPackage(operation(f.root), p, sha, f.options);
  const status = receipt => Object.fromEntries(receipt.snapshot.repositories.filter(repo => repo.role === 'code').map(repo => [repo.path, repo.status]));
  assert.deepEqual(status(first), { 'repos/available': 'existing', 'repos/unavailable': 'source-unavailable' });
  await assert.rejects(fs.access(path.join(f.root, 'repos/unavailable')), { code: 'ENOENT' });
  unavailableOrigins.clear();
  const next = operation(f.root, { id: '00000000-0000-4000-8000-000000000017' });
  next.selection.install_mode = 'existing';
  const second = await installPackage(next, p, sha, { ...f.options, credentials: null });
  assert.deepEqual(status(second), { 'repos/available': 'existing', 'repos/unavailable': 'existing' });
  assert.ok(f.calls.some(call => call.args[1] === 'compile' && call.args.includes('--allow-missing-source')));
});

test('existing workspace preserves custom rules and rejects a conflicting personal skill before writes', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const p = pkg(); await installPackage(operation(f.root), p, digest(JSON.stringify(p)), f.options);
  const agentFile = path.join(f.root, 'AGENTS.md'); await fs.appendFile(agentFile, '\nKeep my personal rule.\n'); const before = await fs.readFile(agentFile);
  const next = operation(f.root, { id: '00000000-0000-4000-8000-000000000002' }); next.selection.install_mode = 'existing';
  const changed = structuredClone(p); changed.files[0] = file(changed.files[0].path, changed.files[0].content + 'An incompatible change.\n');
  await assert.rejects(installPackage(next, changed, digest(JSON.stringify(changed)), f.options), /file_conflict/);
  assert.deepEqual(await fs.readFile(agentFile), before); assert.equal(await fs.readFile(path.join(f.root, '.agents/skills/personal-check/SKILL.md'), 'utf8'), p.files[0].content);
});
test('export leaves raw memory local and empty memory does not require a fake summary', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const p = pkg(); await installPackage(operation(f.root), p, digest(JSON.stringify(p)), f.options);
  const platformFile = file('skills/platform-tool/SKILL.md', '---\nname: platform-tool\ndescription: Platform fixture\n---\nCheck the platform.\n');
  await write(f.root, '.agents/' + platformFile.path, platformFile.content);
  p.agent.skills = [{ name: 'Platform fixture', directory: 'platform-tool' }];
  p.agent.mcp_servers = { docs: { url: 'https://docs.example/mcp', headers: { Authorization: 'Bearer ${DOCS_TOKEN}' } } };
  const source = operation(f.root, { kind: 'export', context: { provider: 'codex', blueprint: p.agent, platform_files: [platformFile] } });
  source.selection = { local_root: f.root, personal_skills: true, rule_extensions: true, memory_mode: 'distill' };
  const first = await exportDraft(source, { run: f.run }); assert.equal(first.needsDistillation, false); assert.ok(first.exclusions.some(item => item.name === 'coding'));
  const empty = await finishDraft(source, { run: f.run }); assert.ok(!empty.files.some(item => item.path === 'knowledge/experience.md')); assert.ok(empty.files.some(item => item.path === 'skills/platform-tool/SKILL.md'));
  assert.equal(empty.files.filter(item => item.path === platformFile.path).length, 1);
  assert.deepEqual(empty.agent.skills, p.agent.skills);
  assert.deepEqual(empty.agent.mcp_servers, p.agent.mcp_servers);
  await write(f.root, '.memory/entries/raw.md', 'RAW_PERSONAL_WORK_RECORD_SHOULD_STAY_LOCAL');
  const draft = await exportDraft(source, { run: f.run }); assert.equal(draft.needsDistillation, true); assert.ok(!JSON.stringify(draft.package).includes('RAW_PERSONAL'));
  await assert.rejects(finishDraft(source, { run: f.run }), /memory_review_required/);
  await write(f.root, `.workspace-compose/seeyon/agents/${opID}/experience.md`, '# Applicability\nSmall code changes.\n# Procedure\nRead the call sites.\n# Verification\nRun focused tests.\n# Limits\nVerify current versions.\n');
  const curated = await finishDraft(source, { run: f.run }); assert.ok(curated.files.some(item => item.path === 'knowledge/experience.md')); assert.ok(!JSON.stringify(curated).includes('RAW_PERSONAL'));
});

test('explicit update replaces unchanged owned files and removes only unchanged retired skills', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const first = pkg(); first.files.push(file('skills/personal-check/references/retired.md', 'Old reusable note.\n'));
  const firstSHA = digest(JSON.stringify(first)); await installPackage(operation(f.root), first, firstSHA, f.options);
  const next = structuredClone(first); next.files[0] = file(first.files[0].path, first.files[0].content + 'Verify changed callers.\n'); next.files = next.files.filter(item => !item.path.endsWith('/retired.md'));
  const update = operation(f.root, { id: '00000000-0000-4000-8000-000000000003', context: { provider: 'codex', previous_operation_id: opID } });
  update.selection.install_mode = 'existing'; update.selection.target_agent_id = '00000000-0000-4000-8000-000000000099';
  const nextSHA = digest(JSON.stringify(next)), options = { ...f.options, previousPackage: first, previousSHA: firstSHA };
  const receipt = await installPackage(update, next, nextSHA, options);
  assert.equal(await fs.readFile(path.join(f.root, '.agents/skills/personal-check/SKILL.md'), 'utf8'), next.files[0].content);
  await assert.rejects(fs.stat(path.join(f.root, '.agents/skills/personal-check/references/retired.md')), { code: 'ENOENT' });
  assert.ok(await fs.stat(path.join(f.root, `.agents/seeyon/agents/${opID}/rules.md`)), 'old instructions remain available for in-flight runs');
  assert.deepEqual(await installPackage(update, next, nextSHA, options), receipt);
  const final = operation(f.root, { id: '00000000-0000-4000-8000-000000000004', context: { provider: 'codex', previous_operation_id: update.id } });
  final.selection.install_mode = 'existing'; final.selection.target_agent_id = update.selection.target_agent_id;
  await fs.appendFile(path.join(f.root, '.agents/skills/personal-check/SKILL.md'), 'My personal modification.\n');
  const third = structuredClone(next); third.files[0] = file(next.files[0].path, next.files[0].content + 'New publisher behavior.\n');
  await assert.rejects(installPackage(final, third, digest(JSON.stringify(third)), { ...f.options, previousPackage: next, previousSHA: nextSHA }), /file_conflict/);
  assert.match(await fs.readFile(path.join(f.root, '.agents/skills/personal-check/SKILL.md'), 'utf8'), /My personal modification/);
});

test('trusted compose is a discoverable project skill and common skill changes are explicit exclusions', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const p = pkg(); const receipt = await installPackage(operation(f.root), p, digest(JSON.stringify(p)), f.options);
  const base = '.agents/skills/workspace-compose/';
  for (const entry of capsule.files) assert.equal(receipt.bootstrap_files[base + entry.path], entry.sha256);
  assert.equal(await fs.readFile(path.join(f.root, '.claude/skills/workspace-compose/scripts/workspace-actions.mjs'), 'utf8'), capsule.files.find(entry => entry.path === 'scripts/workspace-actions.mjs').content);
  await fs.appendFile(path.join(f.root, '.agents/skills/coding/SKILL.md'), '\nMy custom coding extension.\n');
  await fs.writeFile(path.join(f.root, '.agents/skills/coding/binary-fixture.bin'), Buffer.from([0, 1, 255, 2]));
  const op = operation(f.root, { kind: 'export', context: { provider: 'codex', blueprint: p.agent } }); op.selection = { local_root: f.root, personal_skills: true, rule_extensions: true, memory_mode: 'none' };
  const exported = await exportDraft(op, { run: f.run });
  assert.ok(exported.exclusions.some(item => item.name === 'coding' && item.reason === 'modified_managed_skill_requires_personal_delta'));
  assert.ok(exported.exclusions.some(item => item.name === 'workspace-compose' && item.reason === 'trusted_compose_baseline_excluded'));
  assert.ok(!exported.package.files.some(item => item.path.startsWith('skills/coding/') || item.path.startsWith('skills/workspace-compose/')));
});

test('WorkBuddy installs and updates both configured physical adapter roots without overwriting edits', async t => {
  const f = await realComposeFixture(t, { clients: ['codex', 'workbuddy'], windowsAdapters: true });
  if (!f) return;
  const first = pkg(), firstSHA = digest(JSON.stringify(first));
  const second = pkg();
  second.files[0] = file(second.files[0].path, second.files[0].content + '\nUpdated personal skill.\n');
  const secondSHA = digest(JSON.stringify(second));
  const install = async (id, p, sha, options, previous) => {
    const op = operation(f.root, { id });
    if (previous) {
      Object.assign(op.selection, { install_mode: 'existing', target_agent_id: opID });
      op.context.previous_operation_id = previous;
    }
    return installPackage(op, p, sha, options);
  };
  const aliasRoots = ['.workbuddy/skills', '.codebuddy/skills'];
  const verify = async (receipt, p) => {
    for (const alias of aliasRoots) {
      const state = await fs.lstat(path.join(f.root, alias));
      assert.equal(state.isDirectory(), true);
      const personal = `${alias}/personal-check/SKILL.md`;
      const compose = `${alias}/workspace-compose/SKILL.md`;
      assert.equal(digest(await fs.readFile(path.join(f.root, personal))), p.files[0].sha256);
      assert.equal(receipt.materialized_files[personal], p.files[0].sha256);
      assert.equal(digest(await fs.readFile(path.join(f.root, compose))), receipt.bootstrap_files['.agents/skills/workspace-compose/SKILL.md']);
      assert.equal(receipt.bootstrap_files[compose], receipt.bootstrap_files['.agents/skills/workspace-compose/SKILL.md']);
    }
  };
  const initial = await install(opID, first, firstSHA, f.options);
  await verify(initial, first);
  const next = '00000000-0000-4000-8000-000000000007';
  const updated = await install(next, second, secondSHA, { ...f.options, ...versionedBootstrap(nextComposeVersion(1)), previousPackage: first, previousSHA: firstSHA }, opID);
  await verify(updated, second);
  const userFile = '.codebuddy/skills/personal-check/SKILL.md';
  await write(f.root, userFile, 'Keep this local adjustment.\n');
  await assert.rejects(install('00000000-0000-4000-8000-000000000008', first, firstSHA, { ...f.options, ...versionedBootstrap(nextComposeVersion(1)), previousPackage: second, previousSHA: secondSHA }, next), /file_conflict/);
  assert.equal(await fs.readFile(path.join(f.root, userFile), 'utf8'), 'Keep this local adjustment.\n');
});

test('WorkBuddy canonical links expose both skills without duplicate materialization', async t => {
  if (process.platform === 'win32') return t.skip('Unix directory-link integration');
  const f = await realComposeFixture(t, { clients: ['codex', 'workbuddy'] });
  if (!f) return;
  const p = pkg();
  const receipt = await installPackage(operation(f.root), p, digest(JSON.stringify(p)), f.options);
  for (const alias of ['.workbuddy/skills', '.codebuddy/skills']) {
    assert.equal((await fs.lstat(path.join(f.root, alias))).isSymbolicLink(), true);
    assert.equal(digest(await fs.readFile(path.join(f.root, alias, 'personal-check/SKILL.md'))), p.files[0].sha256);
    assert.equal(digest(await fs.readFile(path.join(f.root, alias, 'workspace-compose/SKILL.md'))), receipt.bootstrap_files['.agents/skills/workspace-compose/SKILL.md']);
    assert.ok(!Object.keys(receipt.materialized_files).some(relative => relative.startsWith(alias + '/')));
    assert.ok(!Object.keys(receipt.bootstrap_files).some(relative => relative.startsWith(alias + '/')));
  }
});

test('WorkBuddy Windows adapter setup preserves pre-existing canonical links', async t => {
  const aliases = ['.workbuddy/skills', '.codebuddy/skills'];
  const f = await realComposeFixture(t, { clients: ['codex', 'workbuddy'], windowsAdapters: true, beforeIntegration: async () => {
    const canonical = path.join(f.root, '.agents/skills');
    await fs.mkdir(canonical, { recursive: true });
    for (const alias of aliases) {
      const target = path.join(f.root, alias);
      await fs.mkdir(path.dirname(target), { recursive: true });
      await fs.symlink(canonical, target, process.platform === 'win32' ? 'junction' : 'dir');
    }
  } });
  if (!f) return;
  const p = pkg();
  const receipt = await installPackage(operation(f.root), p, digest(JSON.stringify(p)), f.options);
  for (const alias of aliases) {
    assert.equal((await fs.lstat(path.join(f.root, alias))).isSymbolicLink(), true);
    assert.equal(digest(await fs.readFile(path.join(f.root, alias, 'personal-check/SKILL.md'))), p.files[0].sha256);
    assert.equal(digest(await fs.readFile(path.join(f.root, alias, 'workspace-compose/SKILL.md'))), receipt.bootstrap_files['.agents/skills/workspace-compose/SKILL.md']);
    assert.ok(!Object.keys(receipt.materialized_files).some(relative => relative.startsWith(alias + '/')));
  }
});

test('previously approved capsules without adapter reports retain legacy client copies', async t => {
  const f = await realComposeFixture(t, { clients: ['codex', 'claude', 'workbuddy'], windowsAdapters: true, omitAdapterReport: true });
  if (!f) return;
  const p = pkg();
  const receipt = await installPackage(operation(f.root), p, digest(JSON.stringify(p)), f.options);
  for (const alias of ['.claude/skills', '.workbuddy/skills', '.codebuddy/skills']) {
    assert.equal(receipt.materialized_files[`${alias}/personal-check/SKILL.md`], p.files[0].sha256);
    assert.equal(receipt.bootstrap_files[`${alias}/workspace-compose/SKILL.md`], receipt.bootstrap_files['.agents/skills/workspace-compose/SKILL.md']);
  }
});

test('compose diagnostics persist safe local reasons without reflecting secrets into output', async t => {
  const root = await temp(t), p = pkg();
  const run = async (command, args, options) => {
    if (args[0]?.endsWith('workspace-actions.mjs') && args[1] === 'compose') return { status: 2, stdout: JSON.stringify({ status: 'attention-required', reason: 'base-repositories-incomplete', hint: 'Fix the listed repository before retry.', stdout: 'FIXTURE_PRIVATE_IDENTITY', stages: [{ stage: 'base-repositories', reason: 'remote-server-mismatch' }] }) };
    return runCommand(command, args, options);
  };
  let failure; try { await installPackage(operation(root), p, digest(JSON.stringify(p)), { bootstrap, bootstrapBytes, credentials, run }); } catch (error) { failure = error; }
  assert.equal(failure.safeCode, 'workspace_compose_failed'); assert.ok(failure.localDiagnostic);
  const report = await fs.readFile(path.join(root, failure.localDiagnostic), 'utf8'); assert.match(report, /remote-server-mismatch/); assert.ok(!report.includes(credentials.token));
});

test('durable write intents recover ownership after interruption before the journal commit', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const first = pkg(), firstSHA = digest(JSON.stringify(first)); await installPackage(operation(f.root), first, firstSHA, f.options);
  const second = structuredClone(first); second.files[0] = file(second.files[0].path, second.files[0].content + 'Second version.\n'); const secondSHA = digest(JSON.stringify(second));
  const update = operation(f.root, { id: '00000000-0000-4000-8000-000000000005', context: { provider: 'codex', previous_operation_id: opID } }); update.selection.install_mode = 'existing'; update.selection.target_agent_id = '00000000-0000-4000-8000-000000000099';
  const settings = { ...f.options, previousPackage: first, previousSHA: firstSHA };
  await assert.rejects(installPackage(update, second, secondSHA, { ...settings, afterMaterialize: async relative => { if (relative === '.agents/skills/personal-check/SKILL.md') throw new Error('simulated_write_journal_interruption'); } }), /simulated_write_journal_interruption/);
  const manifestPath = path.join(f.root, `.workspace-compose/seeyon/agents/operations/${update.id}.json`);
  const interrupted = JSON.parse(await fs.readFile(manifestPath)); assert.ok(interrupted.pending_writes['.agents/skills/personal-check/SKILL.md']); assert.equal(interrupted.owned['.agents/skills/personal-check/SKILL.md'], undefined);
  await installPackage(update, second, secondSHA, settings);
  const complete = JSON.parse(await fs.readFile(manifestPath)); assert.equal(complete.owned['.agents/skills/personal-check/SKILL.md'], second.files[0].sha256); assert.deepEqual(complete.pending_writes, {});
  const third = structuredClone(second); third.files[0] = file(third.files[0].path, third.files[0].content + 'Third version.\n');
  const again = operation(f.root, { id: '00000000-0000-4000-8000-000000000006', context: { provider: 'codex', previous_operation_id: update.id } }); again.selection.install_mode = 'existing'; again.selection.target_agent_id = update.selection.target_agent_id;
  await installPackage(again, third, digest(JSON.stringify(third)), { ...f.options, previousPackage: second, previousSHA: secondSHA });
  assert.equal(await fs.readFile(path.join(f.root, '.agents/skills/personal-check/SKILL.md'), 'utf8'), third.files[0].content);
});

test('public draft rejects credential-shaped extra fields before upload', () => {
  for (const mutate of [p => { p.agent.custom_env = { TOKEN: 'nonpatternprivatevalue' }; }, p => { p.private_memory = 'raw record'; }, p => { p.files[0].secret = 'otherprivatevalue'; }]) {
    const p = pkg(); mutate(p); assert.throws(() => validatePackage(p), /unsafe_path/);
  }
});

test('the task HTTP entrypoint uses private credentials separately and reports the actual installation receipt', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const p = pkg(), op = operation(f.root), sha = digest(JSON.stringify(p)), reports = []; let consumed = false, transientSent = false, terminalSent = false, completedAttempts = 0, composeReports = 0;
  const fetcher = async (url, options) => {
    assert.equal(url.origin, 'https://instance.example.invalid'); assert.equal(options.headers.Authorization, 'Bearer mat_fixture');
    if (url.pathname.endsWith('/bootstrap/workspace-compose.skill')) return new Response(bootstrapBytes);
    if (url.pathname.endsWith('/payload')) return Response.json({ operation: op, package_base64: Buffer.from(JSON.stringify(p)).toString('base64'), package_sha256: sha, bootstrap });
    if (url.pathname.endsWith('/credentials')) return Response.json({ gitlab: credentials });
    if (url.pathname.endsWith('/credentials/consumed')) { consumed = true; return Response.json({ status: 'ok' }); }
    if (url.pathname.endsWith('/report')) {
      const body = JSON.parse(options.body); reports.push(body);
      if (body.status === 'running') {
        assert.equal(terminalSent, false, 'heartbeat must drain before final receipt');
        if (body.stage === 'compose' && ++composeReports === 2) { transientSent = true; return Response.json({}, { status: 503 }); }
      }
      if (body.status === 'completed') {
        terminalSent = true;
        if (++completedAttempts === 1) throw new TypeError('response lost after receipt committed');
      }
      return Response.json(body.status === 'completed' ? { state: 'completed', agent_id: 'fixture-installed-agent' } : { state: 'running' });
    }
    throw new Error('unexpected_fixture_request');
  };
  const result = await main([opID], { run: f.run, fetcher, wait: async () => {}, heartbeatIntervalMs: 50, env: { MULTICA_TOKEN: 'mat_fixture', MULTICA_SERVER_URL: 'wss://instance.example.invalid' } });
  assert.equal(result.state, 'completed'); assert.equal(result.agentId, 'fixture-installed-agent'); assert.equal(consumed, true); assert.equal(transientSent, true); assert.equal(completedAttempts, 2);
  const final = reports.find(entry => entry.status === 'completed'); assert.equal(final.receipt.doctor.status, 'passed'); assert.ok(Object.keys(final.receipt.bootstrap_files).length > 20);
  assert.ok(!JSON.stringify(reports).includes(credentials.token)); assert.ok(!JSON.stringify(f.calls).includes('mat_fixture'));
});

test('controlled command interruption returns an unverified-stop result without detaching children', async () => {
  const result = await runCommand(process.execPath, ['-e', 'setTimeout(() => {}, 5000)'], { timeout: 25 });
  assert.equal(result.stopUnverified, true); assert.notEqual(result.status, 0);
});

test('CLI entrypoint resolves a symlinked parent directory instead of silently exiting', async t => {
  const root = await temp(t), alias = path.join(root, 'alias');
  await fs.symlink(path.dirname(new URL(import.meta.url).pathname), alias, process.platform === 'win32' ? 'junction' : 'dir');
  const result = await runCommand(process.execPath, [path.join(alias, 'worker.mjs'), opID, 'prepare'], { env: { ...cleanEnvironment(), MULTICA_TOKEN: '' } });
  assert.notEqual(result.status, 0, 'the CLI must run and report missing task identity through an alias');
});

test('description validation preserves 255 Unicode characters and rejects 256 consistently', () => {
  for (const unit of ['a', '界', '😀']) {
    const p = pkg(); p.agent.description = unit.repeat(255); assert.equal(validatePackage(p).agent.description, p.agent.description);
    p.agent.description += unit; assert.throws(() => validatePackage(p), /agent_description_too_long/);
  }
});

test('HTTP failure keeps allowlisted business errors and safe findings without reflecting arbitrary response text', async () => {
  const server = new URL('https://instance.example.invalid');
  await assert.rejects(requestBytes('/api/seeyon/agents/x', { server, token: 'mat_fixture', fetcher: async () => Response.json({ code: 'agent_description_too_long', error: 'do not echo this private text' }, { status: 400 }) }), error => error.safeCode === 'agent_description_too_long' && !JSON.stringify(error).includes('private text'));
  await assert.rejects(requestBytes('/api/seeyon/agents/x', { server, token: 'mat_fixture', fetcher: async () => Response.json({ code: 'private_content_detected', findings: [{ path: 'agent.instructions', code: 'credential_literal' }, { path: '/home/alice/secret', code: 'credential_literal' }] }, { status: 422 }) }), error => error.safeCode === 'private_content_detected' && error.safeDetails.findings.length === 1);
  for (const [code, status] of [['bootstrap_pin_missing', 409], ['bootstrap_registry_unavailable', 503], ['bootstrap_integrity_error', 503]]) {
    await assert.rejects(requestBytes('/api/seeyon/agents/x', { server, token: 'mat_fixture', fetcher: async () => Response.json({ code, error: 'internal registry details' }, { status }) }), error => error.safeCode === code && error.safeDetails.http_status === status && !JSON.stringify(error).includes('internal registry details'));
  }
});

test('capsule validation rejects incomplete imports, presets, collisions and unsupported personal bootstrap', () => {
  assert.equal(validateBootstrapCapsule(bootstrap, bootstrapBytes).compose_version, capsule.compose_version);
  const checks = [
    p => { p.files = p.files.filter(entry => entry.path !== 'scripts/workspace-binding.mjs'); },
    p => { p.files.push(file('assets/team-preset.json', '{"fixture":"not-a-public-preset"}')); },
    p => { p.files.push(file('scripts/WORKSPACE-ACTIONS.MJS', 'fixture')); },
    p => { const entry = p.files.find(item => item.path === 'scripts/workspace-compose.mjs'); entry.content = entry.content.replaceAll('--personal-identity', '--old-identity').replaceAll('project-personal-for-all-repositories', 'unsupported-identity'); entry.sha256 = digest(entry.content); },
  ];
  for (const mutate of checks) { const p = structuredClone(capsule); mutate(p); const bytes = Buffer.from(JSON.stringify(p)); assert.throws(() => validateBootstrapCapsule({ ...bootstrap, sha256: digest(bytes) }, bytes), /bootstrap_invalid|bootstrap_incomplete|bootstrap_unsupported|unsafe_path/); }
});

test('operation pins do not drift and trusted compose upgrades preserve user edits', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const p = pkg(), sha = digest(JSON.stringify(p));
  await installPackage(operation(f.root), p, sha, f.options);
  const next = operation(f.root, { id: '00000000-0000-4000-8000-000000000071' }); next.selection.install_mode = 'existing';
  const nextBootstrap = versionedBootstrap(nextComposeVersion(1));
  const upgraded = await installPackage(next, p, sha, { ...f.options, ...nextBootstrap });
  assert.equal(upgraded.compose_version, nextComposeVersion(1)); assert.equal(upgraded.bootstrap_sha256, nextBootstrap.bootstrap.sha256);
  const manifest = JSON.parse(await fs.readFile(path.join(f.root, '.workspace-compose/seeyon/agents/compose-installation.json')));
  assert.equal(manifest.bootstrap_sha256, nextBootstrap.bootstrap.sha256); assert.equal(manifest.owned['.agents/skills/workspace-compose/SKILL.md'], upgraded.bootstrap_files['.agents/skills/workspace-compose/SKILL.md']);
  await assert.rejects(installPackage(next, p, sha, { ...f.options, ...versionedBootstrap(nextComposeVersion(2)) }), /bootstrap_pin_changed/);
  await assert.rejects(installPackage(operation(f.root), p, sha, f.options), /bootstrap_downgrade_not_allowed/);
  const skill = path.join(f.root, '.agents/skills/workspace-compose/SKILL.md'); await fs.appendFile(skill, '\nUser-owned local addition.\n'); const before = await fs.readFile(skill);
  const third = operation(f.root, { id: '00000000-0000-4000-8000-000000000072' }); third.selection.install_mode = 'existing';
  await assert.rejects(installPackage(third, p, sha, { ...f.options, ...versionedBootstrap(nextComposeVersion(2)) }), /file_conflict/);
  assert.deepEqual(await fs.readFile(skill), before);
});

test('legacy completed worker journals migrate trusted compose ownership without claiming user files', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const p = pkg(), sha = digest(JSON.stringify(p)); await installPackage(operation(f.root), p, sha, f.options);
  await fs.unlink(path.join(f.root, '.workspace-compose/seeyon/agents/compose-installation.json'));
  const stateFile = path.join(f.root, `.workspace-compose/seeyon/agents/operations/${opID}.json`); const state = JSON.parse(await fs.readFile(stateFile)); delete state.bootstrap_sha256; delete state.bootstrap_version; await fs.writeFile(stateFile, JSON.stringify(state));
  const next = operation(f.root, { id: '00000000-0000-4000-8000-000000000073' }); next.selection.install_mode = 'existing';
  const result = await installPackage(next, p, sha, { ...f.options, ...versionedBootstrap(nextComposeVersion(1)) }); assert.equal(result.compose_version, nextComposeVersion(1));
});

test('failed export reports the safe business code and saves preflight diagnostics locally', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const p = pkg(); p.agent.description = '界'.repeat(255); await installPackage(operation(f.root), p, digest(JSON.stringify(p)), f.options);
  const op = operation(f.root, { kind: 'export', context: { provider: 'codex', blueprint: p.agent } }); op.selection.memory_mode = 'none';
  await exportDraft(op, { run: f.run }); const reports = [];
  const fetcher = async (url, options) => {
    if (url.pathname.endsWith('/payload')) return Response.json({ operation: op });
    if (url.pathname.endsWith('/report')) {
      const body = JSON.parse(options.body); reports.push(body);
      if (body.status === 'completed') return Response.json({ code: 'agent_description_too_long', error: 'private response details must not be reflected' }, { status: 400 });
      return Response.json({ state: body.status === 'failed' ? 'failed' : 'running' });
    }
    throw new Error('unexpected_fixture_request');
  };
  let failure; try { await main([opID, 'finish'], { run: f.run, fetcher, env: { MULTICA_TOKEN: 'mat_fixture', MULTICA_SERVER_URL: 'https://instance.example.invalid' } }); } catch (error) { failure = error; }
  assert.equal(failure.safeCode, 'agent_description_too_long');
  assert.equal(reports.at(-1).error_code, 'agent_description_too_long'); assert.ok(reports.some(report => report.stage === 'preflight'));
  const diagnostic = await fs.readFile(path.join(f.root, failure.localDiagnostic), 'utf8'); assert.match(diagnostic, /agent_description_too_long/); assert.match(diagnostic, /preflight/); assert.ok(!diagnostic.includes('private response details'));
});

test('UTF-8 BOM script bytes remain hash-stable when a pinned capsule is reopened', async t => {
  const root = await temp(t), p = structuredClone(capsule), script = p.files.find(entry => entry.path === 'vendor/js-yaml.mjs');
  script.content = '\uFEFF' + script.content; script.sha256 = digest(script.content);
  const bytes = Buffer.from(JSON.stringify(p)), metadata = { ...bootstrap, sha256: digest(bytes) };
  await unpackBootstrap(root, metadata, bytes); await unpackBootstrap(root, metadata, bytes);
});


test('report retries bounded transient faults without retrying denied or conflicting operations', async () => {
  const transient = status => Object.assign(new Error('temporary'), { safeCode: `server_http_${status}`, safeDetails: { http_status: status } });
  for (const failure of [transient(503), transient(429), new TypeError('network'), Object.assign(new Error('timeout'), { name: 'TimeoutError' })]) {
    let calls = 0; const waits = [];
    assert.deepEqual(await retryReport(async () => { if (++calls === 1) throw failure; return { state: 'completed' }; }, { wait: async ms => waits.push(ms) }), { state: 'completed' });
    assert.equal(calls, 2); assert.deepEqual(waits, [500]);
  }
  let calls = 0; const waits = [];
  await assert.rejects(retryReport(async () => { calls++; throw transient(500); }, { wait: async ms => waits.push(ms) }), /operation_connection_lost/);
  assert.equal(calls, 4); assert.deepEqual(waits, [500, 1500, 3000]);
  for (const status of [400, 401, 403, 409, 422]) {
    calls = 0;
    await assert.rejects(retryReport(async () => { calls++; throw transient(status); }, { wait: async () => assert.fail('must not retry') }));
    assert.equal(calls, 1);
  }
  const controller = new AbortController();
  await assert.rejects(retryReport(async () => { throw transient(503); }, { signal: controller.signal, wait: async () => controller.abort(new Error('cancelled')) }), /cancelled/);
});


const pngContent = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=';
const imageFile = (content = pngContent) => ({ path: 'skills/personal-check/assets/diagram.png', encoding: 'base64', content, sha256: digest(Buffer.from(content, 'base64')) });
test('image packages require v2, canonical base64, raster signatures and decoded byte hashes', () => {
  const p = pkg(); p.format = 'seeyon.agent-package/v2'; p.files.push(imageFile());
  assert.equal(validatePackage(p), p);
  assert.deepEqual(fileBytes(p.files.at(-1)), Buffer.from(pngContent, 'base64'));
  const gifHeader = Buffer.concat([Buffer.from('GIF89a'), Buffer.alloc(7), Buffer.from([59])]);
  assert.deepEqual(fileBytes({ path: 'skills/example/image.gif', encoding: 'base64', content: gifHeader.toString('base64') }), gifHeader);
  for (let i = 0; i < 6; i++) gifHeader[i] |= 128;
  assert.throws(() => fileBytes({ path: 'skills/example/image.gif', encoding: 'base64', content: gifHeader.toString('base64') }), /unsafe_path/);
  for (const mutate of [p => p.format = 'seeyon.agent-package/v1', p => p.files.at(-1).encoding = 'utf8', p => delete p.files.at(-1).encoding,
    p => p.files.at(-1).sha256 = digest(pngContent), p => p.files.at(-1).content += '\n', p => p.files.at(-1).path = 'skills/personal-check/assets/code.js',
    p => p.files.at(-1).path = 'skills/personal-check/assets/diagram.svg', p => p.files.at(-1).content = Buffer.from('not an image').toString('base64'),
    p => p.files.at(-1).content = Buffer.alloc(4 * 1024 * 1024 + 1).toString('base64')]) {
    const invalid = structuredClone(p); mutate(invalid); assert.throws(() => validatePackage(invalid));
  }
  const huge = structuredClone(p); const bytes = Buffer.concat([Buffer.from(pngContent, 'base64'), Buffer.alloc(3 * 1024 * 1024)]);
  huge.files.push({ ...imageFile(bytes.toString('base64')), path: 'skills/personal-check/assets/other.png' });
  huge.files.push({ ...imageFile(bytes.toString('base64')), path: 'skills/personal-check/assets/third.png' });
  assert.throws(() => validatePackage(huge), /unsafe_path/);
});

test('images survive export, install, update, user-conflict protection and owned removal byte-for-byte', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const p = pkg(); p.format = 'seeyon.agent-package/v2'; p.files.push(imageFile());
  const sha = digest(JSON.stringify(p));
  const receipt = await installPackage(operation(f.root), p, sha, f.options);
  const relative = '.agents/skills/personal-check/assets/diagram.png';
  assert.deepEqual(await fs.readFile(path.join(f.root, relative)), Buffer.from(pngContent, 'base64'));
  assert.equal(receipt.files[relative], p.files.at(-1).sha256);
  const exportedOp = operation(f.root, { kind: 'export', context: { provider: 'codex', blueprint: p.agent } });
  exportedOp.selection.personal_skills = true;
  const draft = await exportDraft(exportedOp, { run: f.run });
  assert.equal(draft.package.format, 'seeyon.agent-package/v2');
  assert.deepEqual(draft.package.files.find(file => file.path.endsWith('diagram.png')), imageFile());
  const finished = await finishDraft(exportedOp, { run: f.run });
  assert.equal(finished.files.find(file => file.path.endsWith('diagram.png')).sha256, p.files.at(-1).sha256);
  const next = structuredClone(p); const nextBytes = Buffer.concat([Buffer.from(pngContent, 'base64'), Buffer.from('new fixture bytes')]);
  next.files[next.files.length - 1] = imageFile(nextBytes.toString('base64'));
  const update = operation(f.root, { id: '00000000-0000-4000-8000-000000000002', context: { provider: 'codex', previous_operation_id: opID } });
  update.selection.install_mode = 'existing'; update.selection.target_agent_id = '00000000-0000-4000-8000-000000000050';
  await fs.appendFile(path.join(f.root, relative), 'my local change');
  await assert.rejects(installPackage(update, next, digest(JSON.stringify(next)), { ...f.options, previousPackage: p, previousSHA: sha }), /file_conflict/);
  await fs.writeFile(path.join(f.root, relative), Buffer.from(pngContent, 'base64'));
  const nextSHA = digest(JSON.stringify(next));
  await installPackage(update, next, nextSHA, { ...f.options, previousPackage: p, previousSHA: sha });
  assert.deepEqual(await fs.readFile(path.join(f.root, relative)), nextBytes);
  const removed = structuredClone(next); removed.files = removed.files.filter(file => !file.encoding); removed.format = 'seeyon.agent-package/v1';
  const final = operation(f.root, { id: '00000000-0000-4000-8000-000000000003', context: { provider: 'codex', previous_operation_id: update.id } });
  final.selection.install_mode = 'existing'; final.selection.target_agent_id = update.selection.target_agent_id;
  await installPackage(final, removed, digest(JSON.stringify(removed)), { ...f.options, previousPackage: next, previousSHA: nextSHA });
  await assert.rejects(fs.stat(path.join(f.root, relative)), { code: 'ENOENT' });
});

test('prepare diagnostics retain safe structured stderr from current compose', async t => {
  const root = await temp(t);
  await assert.rejects(installPackage(operation(root),pkg(),digest(JSON.stringify(pkg())),{
    bootstrap,bootstrapBytes,credentials,
    run: async (_command,args) => args[0]?.endsWith('workspace-config.mjs')
      ? {status:1,stdout:'',stderr:JSON.stringify({status:'failed',reason:'workspace-yaml-personal-identity-not-allowed',token:'secret-value'})}
      : {status:0,stdout:'v22'},
  }), error => {
    assert.equal(error.safeCode,'workspace_prepare_failed');
    assert.equal(error.safeDetails.reason,'workspace-yaml-personal-identity-not-allowed');
    assert.ok(!JSON.stringify(error.safeDetails).includes('secret-value'));
    return true;
  });
});

test('registration inventory records remote index identity without claiming source', async t => {
  const root=await temp(t);
  await write(root,'.agents/skills/.ai-toolkit-core-install.json',{skills:['coding']});
  await write(root,'.agents/skills/coding/SKILL.md','Baseline skill');
  const metadata={branch:'master',commit:'a'.repeat(40),generation:'g1',sha256:'b'.repeat(64),service:'https://ai-coding.example.invalid',acquisition_reason:'git-permission-denied'};
  await write(root,'repos/dependency/.codegraph/remote.json',metadata);
  const info={root,state:{completed_at:'2026-11-02T00:00:00Z'},snapshot:{integration:{clients:['claude']}}};
  const doctor={repositories:[{path:'repos/dependency',role:'code',status:'remote-index',branch:metadata.branch,head:metadata.commit,generation:'g1',index:'present-not-executed'}],checks:[{name:'configuration',status:'pass'}]};
  const result=await captureWorkspaceSnapshot(info,doctor,pkg());
  assert.equal(result.repositories[0].source_available,false);
  assert.equal(result.repositories[0].sha256,metadata.sha256);
  assert.equal(result.repositories[0].generation,'g1');
  assert.equal(result.skills[0].origin,'baseline');
  doctor.repositories[0].head='c'.repeat(40);
  await assert.rejects(captureWorkspaceSnapshot(info,doctor,pkg()),/invalid_workspace_snapshot/);
});

test('Cursor installation reserves project MCP for the platform and reports safe conflicts after a transient failure', async t => {
  const f = await realComposeFixture(t, { clients: ['cursor'] }); if (!f) return;
  const op = operation(f.root, { context: { provider: 'cursor' } });
  const p = pkg(); p.requirements.providers = ['cursor'];
  const bytes = Buffer.from(JSON.stringify(p));
  await installPackage(op, p, digest(bytes), f.options);
  assert.ok(f.calls.some(call => call.args.includes('--multica-managed-cursor-mcp')));
  await assert.rejects(fs.access(path.join(f.root, '.cursor/mcp.json')), { code: 'ENOENT' });

  const next = operation(f.root, { id: '00000000-0000-4000-8000-000000000009', context: op.context });
  next.selection.install_mode = 'existing';
  const custom = '{"mcpServers":{"personal":{"command":"node"}}}';
  await write(f.root, '.cursor/mcp.json', custom);
  const reports = [];
  const fetcher = async (url, options) => {
    if (url.pathname === bootstrap.url) return new Response(bootstrapBytes);
    if (url.pathname.endsWith('/payload')) return Response.json({ operation: next, package_base64: bytes.toString('base64'), package_sha256: digest(bytes), bootstrap });
    if (url.pathname.endsWith('/credentials')) return Response.json({});
    if (url.pathname.endsWith('/report')) {
      const body = JSON.parse(options.body);
      if (body.status === 'failed') {
        reports.push(body);
        return Response.json({}, { status: reports.length === 1 ? 503 : 200 });
      }
      return Response.json({ state: 'running' });
    }
    throw new Error('unexpected fixture request');
  };
  await assert.rejects(main([next.id], {
    env: { MULTICA_SERVER_URL: 'https://instance.example.invalid', MULTICA_TOKEN: 'mat_fixture' },
    fetcher, wait: async () => {},
    run: async (command, args, options) => {
      if (args[1] !== 'compose') return f.run(command, args, options);
      assert.ok(args.includes('--multica-managed-cursor-mcp'));
      return runCommand(command, args, options);
    },
  }), /workspace_compose_failed/);
  const expected = { status: 'failed', error_code: 'workspace_compose_failed', workspace_conflicts: [{ path: '.cursor/mcp.json', reason: 'cursor-project-mcp-conflict' }] };
  assert.deepEqual(reports, [expected, expected]);
  assert.equal(await fs.readFile(path.join(f.root,'.cursor/mcp.json'), 'utf8'), custom);
});


test('memory materialization confines server files to the authorized agent snapshot', () => {
  const agent = '00000000-0000-4000-8000-000000000002';
  const entry = '00000000-0000-4000-8000-000000000003';
  const op = { context: { memory_bundle: { agent_id: agent, task_id: opID } } };
  const base = `.agents/multica/memory/${agent}/runs/${opID}/`;
  const files = [file(base + 'index.md', 'Memory index'), file(base + `experiences/${entry}.md`, 'Verified experience')];
  assert.equal(memoryMaterialization(op, files).length, 2);
  assert.throws(() => memoryMaterialization(op, [files[0], file('.agents/skills/injected/SKILL.md', 'outside scope')]), /invalid_memory/);
  assert.throws(() => memoryMaterialization(op, [files[0], file(base + '../AGENTS.md', 'outside run')]), /unsafe_path/);
  assert.throws(() => memoryMaterialization(op, [files[0], { ...files[1], sha256: '0'.repeat(64) }]), /invalid_memory/);
  assert.throws(() => memoryMaterialization({context:{}}, files), /invalid_memory/);
});

test('default embedded install reads newly synced library while tasks retain their snapshot', async t => {
  const f = await realComposeFixture(t);
  if (!f) return;
  const agentID = '00000000-0000-4000-8000-000000000099';
  const workspaceID = '00000000-0000-4000-8000-000000000098';
  const syncID = '00000000-0000-4000-8000-000000000097';
  const base = `.agents/multica/memory/${agentID}`;
  const taskPath = `runs/${opID}/`;
  const bodies = Array.from({length: 510}, (_, i) => {
    const path = `experiences/00000000-0000-4000-8000-${String(i+1).padStart(12,'0')}.md`;
    return [path, `Exact original procedure ${i}`];
  });
  const initialIndex = bodies.map(([p],i)=>`- Published topic ${i}: \`${p}\`\n`).join('');
  const entries = Object.fromEntries(bodies.map(([p,c])=>[p,digest(c)]));
  const manifest = {
    format: 'multica.agent-memory/v1', agent_id: agentID, workspace_id: workspaceID,
    task_id: opID, checksum: digest('initial bundle'), captured_at: '2026-11-10T00:00:00Z',
    index_path: 'index.md', files: { 'index.md': digest(initialIndex), ...entries },
  };
  const p = pkg();
  const op = operation(f.root, { context: { provider: 'codex', memory_bundle: { agent_id: agentID, task_id: opID } } });
  const receipt = await installPackage(op, p, digest(JSON.stringify(p)), {
    ...f.options,
    memoryFiles: [
      ...bodies.map(([p,c])=>file(`${base}/${taskPath}${p}`, c)),
      file(`${base}/${taskPath}index.md`, initialIndex),
      file(`${base}/${taskPath}manifest.json`, JSON.stringify(manifest)),
      file(`${base}/manifest.json`, JSON.stringify({ ...manifest, index_path: `${taskPath}index.md`, files: Object.fromEntries(Object.entries(manifest.files).map(([p,h]) => [taskPath+p, h])) })),
    ],
  });
  assert.equal(receipt.compose_version, capsule.compose_version);
  const readScript = '.workspace-compose/bin/workspace-memory.mjs';
  const canonicalReader = '.agents/skills/workspace-compose/scripts/workspace-memory.mjs';
  assert.equal(digest(await fs.readFile(path.join(f.root, readScript))), receipt.bootstrap_files[canonicalReader]);
  const env = { ...process.env };
  delete env.MULTICA_TASK_ID;
  delete env.MULTICA_AGENT_ID;
  const context = overrides => JSON.parse(execFileSync(process.execPath, [path.join(f.root, readScript), 'context', '--workspace', f.root, '--agent-id', agentID], { encoding: 'utf8', env: { ...env, ...overrides } }));
  assert.equal(context().fileCount, bodies.length+1);
  assert.equal(await fs.readFile(path.join(f.root, context().index), 'utf8'), initialIndex);
  for (const [p,body] of bodies) {
    assert.equal(receipt.memory_files[`${base}/${taskPath}${p}`], digest(body));
  }

  const libraryIndex = '# Latest synchronized library B\n';
  const indexPath = `runs/${syncID}/index.md`;
  await write(f.root, `${base}/library/${indexPath}`, libraryIndex);
  await write(f.root, `${base}/library/manifest.json`, { ...manifest, task_id: syncID, index_path: indexPath, files: { [indexPath]: digest(libraryIndex) } });
  const standalone = context();
  assert.equal(standalone.projection, 'library');
  assert.equal(await fs.readFile(path.join(f.root, standalone.index), 'utf8'), libraryIndex);
  const task = context({ MULTICA_TASK_ID: opID, MULTICA_AGENT_ID: agentID });
  assert.equal(task.projection, 'task');
  assert.equal(await fs.readFile(path.join(f.root, task.index), 'utf8'), initialIndex);
  await fs.rm(path.join(f.root, base, 'library/manifest.json'));
  assert.throws(() => context(), error => error.status === 2 && /memory-file-missing/.test(error.stdout));
  assert.equal(context({ MULTICA_TASK_ID: opID, MULTICA_AGENT_ID: agentID }).projection, 'task');
});


test('legacy installation update initializes memory current pointer and preserves it on retry', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const p = pkg(), sha = digest(JSON.stringify(p));
  await installPackage(operation(f.root), p, sha, f.options);
  const agentID = '00000000-0000-4000-8000-000000000099', taskID = '00000000-0000-4000-8000-000000000098';
  const entryID = '00000000-0000-4000-8000-000000000097', workspaceID = '00000000-0000-4000-8000-000000000096';
  const base = `.agents/multica/memory/${agentID}/`, run = `runs/${taskID}/`;
  const contents = { 'index.md': '# Memory\n', [`experiences/${entryID}.md`]: 'Check the latest project facts before applying this experience.\n' };
  const files = Object.fromEntries(Object.entries(contents).map(([p,c]) => [p,digest(c)]));
  const manifest = { format:'multica.agent-memory/v1',agent_id:agentID,workspace_id:workspaceID,task_id:taskID,checksum:digest('bundle fixture'),captured_at:'2026-11-10T00:00:00Z',index_path:'index.md',files };
  const current = { ...manifest, index_path: run + 'index.md', files: Object.fromEntries(Object.entries(files).map(([p,h])=>[run+p,h])) };
  const memoryFiles = [...Object.entries(contents).map(([p,c])=>file(base+run+p,c)),file(base+run+'manifest.json',JSON.stringify(manifest)),file(base+'manifest.json',JSON.stringify(current))];
  const update = operation(f.root,{id:taskID,context:{provider:'codex',previous_operation_id:opID,memory_bundle:{agent_id:agentID,task_id:taskID}}});
  update.selection.install_mode='existing';update.selection.target_agent_id=agentID;
  const options={...f.options,previousPackage:p,previousSHA:sha,memoryFiles};
  const receipt=await installPackage(update,p,sha,options);
  assert.equal(receipt.memory_files[base+'manifest.json'],digest(JSON.stringify(current)));
  for (const [p,h] of Object.entries(receipt.memory_files)) assert.equal(digest(await fs.readFile(path.join(f.root,p))),h);
  const again=await installPackage(update,p,sha,options);
  assert.equal(again.workspace_status,'ready');
  assert.equal(await fs.readFile(path.join(f.root,base+'manifest.json'),'utf8'),JSON.stringify(current));
  assert.equal(Object.keys(again.memory_files).length,memoryFiles.length-1);
});


test('exported rules exclude daemon task identity and managed runtime briefing', () => {
  const text = 'Personal rule before.\n<!-- workspace-compose:platform:start -->\nBASELINE\n<!-- workspace-compose:platform:end -->\n<!-- workspace-compose:workflow:start -->\nWORKFLOW\n<!-- workspace-compose:workflow:end -->\n<!-- BEGIN MULTICA-RUNTIME (auto-managed; do not edit) -->\nPRIVATE_TASK_IDENTITY_AND_RESOURCE_PATHS\n<!-- END MULTICA-RUNTIME -->\n<!-- MULTICA-RUNTIME original-boundary: "\\n" blank -->\nPersonal rule after.';
  const actual=reusableRules(text);
  assert.match(actual,/Personal rule before/);assert.match(actual,/Personal rule after/);
  for (const secret of ['PRIVATE_TASK_IDENTITY','MULTICA-RUNTIME','BASELINE','WORKFLOW']) assert.ok(!actual.includes(secret));
  assert.throws(()=>reusableRules('Personal\n<!-- BEGIN MULTICA-RUNTIME (auto-managed; do not edit) -->\nunfinished task briefing'),/workspace_rules_unknown/);
});


test('memory registration excludes private files before writing and rejects tracked content', async t => {
  const root=await temp(t);await write(root,'.agents/multica/memory/.gitignore','# Keep custom exclusions\nlocal-draft\n');
  const run=async()=>({status:0,stdout:''});await protectMemoryFiles(root,run);
  const ignore=await fs.readFile(path.join(root,'.agents/multica/memory/.gitignore'),'utf8');
  assert.match(ignore,/local-draft/);assert.match(ignore,/^\*$/m);
  await protectMemoryFiles(root,run);assert.equal(await fs.readFile(path.join(root,'.agents/multica/memory/.gitignore'),'utf8'),ignore);
  await assert.rejects(protectMemoryFiles(root,async()=>({status:0,stdout:'.agents/multica/memory/private.md\0'})),/file_conflict/);
});

test('memory registration overrides earlier Git ignore negations before writing private content', async t => {
  const root = await temp(t);
  execFileSync('git', ['init', '--quiet', root]);
  const relative = '.agents/multica/memory/.gitignore';
  const previous = '*\n!*/\n!*.md\n';
  await write(root, relative, previous);
  await protectMemoryFiles(root);
  const protectedIgnore = await fs.readFile(path.join(root, relative), 'utf8');
  assert.ok(protectedIgnore.startsWith(previous), 'existing local rules must be preserved');
  const memory = `.agents/multica/memory/${opID}/runs/00000000-0000-4000-8000-000000000002/rules/00000000-0000-4000-8000-000000000003.md`;
  await write(root, memory, 'PRIVATE_MEMORY_FIXTURE');
  execFileSync('git', ['-C', root, 'add', '-A']);
  assert.equal(execFileSync('git', ['-C', root, 'ls-files'], { encoding: 'utf8' }), '', 'ordinary staging must not include private memory');
  await protectMemoryFiles(root);
  assert.equal(await fs.readFile(path.join(root, relative), 'utf8'), protectedIgnore, 'protection must remain idempotent');
});

test('platform skills and MCP travel with the package and reject credential literals', () => {
  const p = pkg();
  const directory = p.files[0].path.split('/')[1];
  p.agent.skills = [{ name: 'Review skill', directory }];
  p.agent.mcp_servers = { docs: { url: 'https://docs.example/mcp?tenant=${TENANT}&api_key=${DOCS_KEY}', headers: { Authorization: 'Bearer ${DOCS_TOKEN}' } } };
  assert.deepEqual(validatePackage(p).agent.skills, p.agent.skills);
  const missing = structuredClone(p); missing.agent.skills[0].directory = 'absent';
  assert.throws(() => validatePackage(missing), /invalid_package/);
  for (const config of [
    { url: 'https://docs.example?key=private-value' },
    { url: 'https://docs.example', headers: { Authorization: 'Bearer private-value' } },
    { url: 'https://docs.example', headers: { Authorization: 'private-value${DOCS_TOKEN}' } },
    { command: 'npx', args: ['--token', 'private-value'] },
  ]) {
    const rejected = structuredClone(p); rejected.agent.mcp_servers.docs = config;
    assert.throws(() => validatePackage(rejected), /private_content_detected/);
  }
});


test('existing workspace product is checked read-only before credentials and compose', async t => {
  const root = await temp(t), calls = [];
  await write(root, 'workspace.yaml', 'workspace: {product_line: comi}\n');
  const op = operation(root);
  op.selection.install_mode = 'existing';
  await assert.rejects(prepareWorkspace(op, pkg(), {
    bootstrap, bootstrapBytes,
    run: async (command, args) => {
      calls.push(args);
      if (args[1] === 'compile') return {status:0,stdout:JSON.stringify({status:'checked',productLine:'comi'})};
      return {status:0,stdout:'node fixture'};
    },
  }), error => error.safeCode === 'product_incompatible');
  assert.ok(calls.some(args => args[1] === 'compile' && args.includes('--dry-run')));
  assert.ok(!calls.some(args => ['prepare','configure','compose'].includes(args[1])));
});

test('existing custom product workspace installs without a preset or YAML rewrite', async t => {
  const f = await realComposeFixture(t); if (!f) return;
  const trusted = await unpackBootstrap(f.root, bootstrap, bootstrapBytes);
  const configScript = path.join(trusted.directory, 'scripts/workspace-config.mjs');
  const prepared = await f.run(process.execPath, [configScript, 'prepare', '--workspace', f.root, '--product-line', 'v8'], { cwd: f.root });
  assert.equal(prepared.status, 0);
  const module = await import(pathToFileURL(configScript).href);
  const state = module.readWorkspaceConfig(f.root);
  state.config.workspace.product_line = 'other';
  for (const repository of state.config.meta_repos) {
    if (['meta', 'specs', 'testcase'].includes(repository.role)) repository.url = `https://gitlab.example.invalid/plaza-fixture/${repository.name}.git`;
  }
  await write(f.root, 'workspace.yaml', state.config);
  const original = await fs.readFile(path.join(f.root, 'workspace.yaml'), 'utf8');
  const p = pkg(); p.requirements.product_line = 'other';
  const op = operation(f.root); op.selection.product_line = 'other'; op.selection.install_mode = 'existing';
  const before = f.calls.length;
  const receipt = await installPackage(op, p, digest(JSON.stringify(p)), f.options);
  assert.equal(receipt.product_line, 'other');
  assert.equal(receipt.workspace_status, 'ready');
  assert.equal(await fs.readFile(path.join(f.root, 'workspace.yaml'), 'utf8'), original);
  assert.ok(!f.calls.slice(before).some(call => call.args[1] === 'prepare'));
});

test('direct workspace experience export retains all documents byte-for-byte without a model turn', async t => {
  const root = await temp(t), yaml = 'local memory publication';
  await write(root, 'workspace.yaml', yaml);
  await write(root, '.workspace-compose/config-snapshot.json', { workspaceYamlSha256: digest(yaml), productLine: 'v8' });
  await write(root, '.workspace-compose/assets/package-version.json', { version: capsule.compose_version });
  await write(root, '.agents/skills/.ai-toolkit-core-install.json', { skills: CORE });
  for (const name of CORE) await write(root, `.agents/skills/${name}/SKILL.md`, `---\nname: ${name}\ndescription: Test\n---\n`);
  const customRules = '# 项目规则\n\n复用仓库已有的测试夹具。';
  await write(root, 'AGENTS.md', customRules);
  const op = operation(root, { kind: 'export', context: { provider: 'pi', blueprint: pkg().agent } });
  op.selection.rule_extensions = true;
  op.selection.memory_mode = 'entries';
  const opts = { run: async () => ({ status: 0 }) };
  for (let i = 0; i < 12; i++) await write(root, `.memory/entries/业务${i}.md`, `# 业务｜规则 ${i}\n\n原文  ${i}\n`);
  const draft = await exportDraft(op, opts);
  assert.equal(draft.needsDistillation, false);
  assert.deepEqual(draft.memoryPaths, []);
  const published = await finishDraft(op, opts);
  assert.equal(published.files.length, 13);
  assert.equal(published.files.find(f => f.path === 'profile/rules.md')?.content, customRules);
  for (let i = 0; i < 12; i++) {
    const key = digest(JSON.stringify([op.selection.runtime_id, root, `业务${i}.md`]));
    const doc = published.files.find(f => f.path === `knowledge/entries/${key}.md`);
    assert.equal(doc.content, `# 业务｜规则 ${i}\n\n原文  ${i}\n`);
  }
  await write(root, '.memory/entries/private.md', 'password: private-test-credential\n');
  await assert.rejects(exportDraft(op, opts), /private_content_detected/);
  await fs.unlink(path.join(root, '.memory/entries/private.md'));
  await fs.symlink(path.join(root, 'workspace.yaml'), path.join(root, '.memory/entries/linked.md'));
  await assert.rejects(exportDraft(op, opts), /unsafe_path/);
  await fs.unlink(path.join(root, '.memory/entries/linked.md'));
  await write(root, '.memory/entries/oversize.md', 'x'.repeat(32 * 1024 + 1));
  await assert.rejects(exportDraft(op, opts), /memory_export_limit/);
});

test('embedded recorder keeps business-only writes and reads both released version-three formats', async t => {
  const root = await temp(t);
  const trusted = await unpackBootstrap(root, bootstrap, bootstrapBytes);
  const script = path.join(trusted.directory, 'scripts/task-summary.mjs');
  const run = (...args) => JSON.parse(execFileSync(process.execPath, [script, ...args, '--workspace', root], { encoding: 'utf8' }));
  const title = '退款到账后排除订单返现';
  const lesson = '退款已到账时，青篱活动的返现订单应从统计中排除。';
  const id = 'cashback-review';
  await write(root, 'facts.json', { taskId: id, title, experiences: [{ kind: 'business', lesson }, { kind: 'workspace', lesson: '工作区组装完成' }] });
  run('enqueue', '--input', 'facts.json');
  let state;
  for (let i = 0; i < 50; i++) {
    state = run('status', '--id', id);
    if (state.status === 'done') break;
    await new Promise(resolve => setTimeout(resolve, 30));
  }
  assert.equal(state.status, 'done');
  assert.match(state.entry, /退款到账后排除订单返现-[a-f0-9]{12}\.md$/);
  const body = await fs.readFile(path.join(root, state.entry), 'utf8');
  assert.ok(body.startsWith('# ' + title + '\n')); assert.ok(body.includes(lesson)); assert.ok(!body.includes('组装完成'));
  assert.equal(run('recall', '--query', '帮我看看退款到账以后这笔订单还算不算返现？').entries[0].path, state.entry);
  await write(root, 'facts.json', { title: '初始化', experiences: [{kind:'workspace',lesson:'工作区初始化完成'}] });
  assert.equal(run('enqueue', '--input', 'facts.json').status, 'skipped');
  const createdAt = '2026-11-29T00:00:00.000Z';
  const businessFacts = { experiences: [{ kind: 'business', lesson }] };
  const taskFacts = { task: '复核返现', outcome: '已经核对有效订单', decisions: [], validation: [], followUps: [], files: [] };
  for (const [oldId, facts, semantic] of [['old-business',businessFacts,false], ['old-title',taskFacts,true]]) {
    const entry = '.memory/entries/2026-11-29-' + (semantic ? title + '-' + digest(JSON.stringify(oldId)).slice(0,12) : oldId) + '.md';
    await write(root, '.memory/inbox/' + oldId + '.json', { version:1, formatVersion:3, id:oldId, status:'queued', createdAt, entry, fingerprint:digest(JSON.stringify(facts)), facts, ...(semantic ? {title} : {}) });
    assert.equal(run('retry', '--id', oldId).entry, entry);
    assert.ok((await fs.readFile(path.join(root, entry),'utf8')).includes(semantic ? taskFacts.outcome : lesson));
  }
});
