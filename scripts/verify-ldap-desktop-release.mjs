#!/usr/bin/env node
import { createHash } from "node:crypto";
import { existsSync, readFileSync, statSync } from "node:fs";
import { join, basename } from "node:path";
import { execFileSync } from "node:child_process";

const root = process.argv[2];
if (!root) throw new Error("Usage: verify-ldap-desktop-release.mjs <release-directory>");
const version = process.argv[3];
if (!version) throw new Error("Missing release version");

const expected = [
  `multica-desktop-${version}-mac-arm64.dmg`,
  `multica-desktop-${version}-mac-arm64.zip`,
  `multica-desktop-${version}-mac-x64.dmg`,
  `multica-desktop-${version}-mac-x64.zip`,
  `multica-desktop-${version}-windows-arm64.exe`,
  `multica-desktop-${version}-windows-x64.exe`,
  `multica-desktop-${version}-linux-arm64.AppImage`,
  `multica-desktop-${version}-linux-arm64.deb`,
  `multica-desktop-${version}-linux-aarch64.rpm`,
  `multica-desktop-${version}-linux-x86_64.AppImage`,
  `multica-desktop-${version}-linux-amd64.deb`,
  `multica-desktop-${version}-linux-x86_64.rpm`,
];
const digest = (path, algorithm = "sha256") => createHash(algorithm).update(readFileSync(path)).digest("hex");
for (const name of expected) {
  const path = join(root, name);
  if (!existsSync(path) || statSync(path).size <= 1024) throw new Error(`invalid or missing package: ${name}`);
  if (name.endsWith(".deb")) {
    const members = execFileSync("ar", ["t", path], { encoding: "utf8" });
    for (const member of ["debian-binary", "control.tar.xz", "data.tar.xz"]) {
      if (!members.includes(member)) throw new Error(`${name} is missing ${member}`);
    }
  }
}
const sumsPath = join(root, "SHA256SUMS");
const sums = readFileSync(sumsPath, "utf8").trim().split(/\r?\n/);
for (const line of sums) {
  const match = line.match(/^([0-9a-f]{64})\s+(.+)$/);
  if (!match) throw new Error(`invalid SHA256SUMS line: ${line}`);
  const file = join(root, match[2]);
  if (!existsSync(file) || digest(file) !== match[1]) throw new Error(`checksum mismatch: ${match[2]}`);
}
const updates = join(root, "updates");
for (const name of ["mac-arm64.json", "mac-x64.json"]) {
  const metadata = JSON.parse(readFileSync(join(updates, name), "utf8"));
  if (metadata.version !== version || metadata.signature?.algorithm !== "ed25519") {
    throw new Error(`unsigned or wrong-version metadata: ${name}`);
  }
  const payload = join(updates, metadata.payload.file);
  if (statSync(payload).size !== metadata.payload.size || digest(payload) !== metadata.payload.sha256) {
    throw new Error(`metadata payload mismatch: ${name}`);
  }
}
console.log(`release verified: ${version}, ${expected.length} packages, signed macOS metadata`);
