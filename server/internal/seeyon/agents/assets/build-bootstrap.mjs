#!/usr/bin/env node
// Build only from the explicitly supplied, reviewed canonical compose source.
import fs from 'node:fs/promises';
import path from 'node:path';
import { createHash } from 'node:crypto';
import { BOOTSTRAP_FORMAT, isMainModule, validateBootstrapCapsule } from './worker.mjs';

const hash = value => createHash('sha256').update(value).digest('hex');
export async function buildBootstrap(source) {
  const root = await fs.realpath(source);
  const files = [];
  async function add(relative) {
    const file = path.join(root, relative);
    const stat = await fs.lstat(file);
    if (stat.isSymbolicLink()) throw new Error('bootstrap_source_link');
    if (stat.isDirectory()) {
      for (const name of (await fs.readdir(file)).sort()) await add(`${relative}/${name}`);
      return;
    }
    if (relative === 'assets/workspace.yaml') return;
    if (!stat.isFile() || stat.nlink !== 1 || stat.size > 4 * 1024 * 1024) throw new Error('bootstrap_source_invalid');
    const data = await fs.readFile(file);
    const content = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(data);
    if (/-----BEGIN (?:RSA |EC |OPENSSH )?PRIVATE KEY-----|\bglpat-[\w-]{16,}/i.test(content)) throw new Error('bootstrap_source_secret');
    files.push({ path: relative, content, sha256: hash(data) });
  }
  for (const entry of ['SKILL.md', 'scripts', 'assets', 'vendor', 'references']) await add(entry);
  const version = JSON.parse(files.find(item => item.path === 'assets/package-version.json').content);
  if (version.name !== 'workspace-compose' || !/^\d{4}\.\d{2}\.\d{2}\.\d+$/.test(version.version)) throw new Error('bootstrap_version_invalid');
  files.sort((a, b) => a.path < b.path ? -1 : a.path > b.path ? 1 : 0);
  const bytes = Buffer.from(`${JSON.stringify({ format: BOOTSTRAP_FORMAT, compose_version: version.version, files }, null, 2)}\n`);
  validateBootstrapCapsule({ format: BOOTSTRAP_FORMAT, compose_version: version.version, sha256: hash(bytes) }, bytes);
  return bytes;
}
if (await isMainModule(process.argv[1], import.meta.url)) {
  const source = process.argv[2];
  if (!source) throw new Error('explicit_compose_source_required');
  const bytes = await buildBootstrap(source);
  const target = new URL('./workspace-compose.bootstrap.json', import.meta.url);
  await fs.writeFile(target, bytes);
  await fs.writeFile(new URL('./workspace-compose.bootstrap.sha256', import.meta.url), `${hash(bytes)}\n`);
  console.log(JSON.stringify({ format: 'seeyon.workspace-compose-bootstrap/v1', sha256: hash(bytes), bytes: bytes.length }));
}
