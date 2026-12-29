import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { DEV_PACKAGE_VERSION } from '../lib/version.js';

const REPO_ROOT = path.resolve(fileURLToPath(new URL('..', import.meta.url)), '..');

test('npm package manifest is the canonical promptpacket thin wrapper', () => {
  const manifestPath = path.join(REPO_ROOT, 'npm', 'package.json');
  const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
  assert.equal(manifest.name, 'promptpacket');
  assert.equal(manifest.version, DEV_PACKAGE_VERSION);
  assert.equal(manifest.type, 'module');
  assert.equal(manifest.license, 'MIT');
  assert.equal(manifest.private, undefined);
  assert.deepEqual(manifest.bin, { promptpacket: 'bin/promptpacket.js' });
  assert.ok(Array.isArray(manifest.files));
  assert.ok(manifest.files.includes('bin/'));
  assert.ok(manifest.files.includes('lib/'));
  assert.ok(manifest.files.includes('README.md'));
  assert.ok(manifest.files.includes('LICENSE'));
  assert.ok(!manifest.files.some((entry) => entry.includes('test') || entry.includes('scripts')));
  assert.equal(manifest.engines.node, '>=22.14.0');
  assert.deepEqual(manifest.scripts, { test: 'node --test' });
});

test('npm/LICENSE matches the repository LICENSE and README is package-facing', () => {
  const rootLicense = fs.readFileSync(path.join(REPO_ROOT, 'LICENSE'), 'utf8').replaceAll('\r\n', '\n');
  const packageLicense = fs.readFileSync(path.join(REPO_ROOT, 'npm', 'LICENSE'), 'utf8').replaceAll('\r\n', '\n');
  assert.equal(packageLicense, rootLicense);
  const readme = fs.readFileSync(path.join(REPO_ROOT, 'npm', 'README.md'), 'utf8');
  assert.ok(readme.includes('PROMPTPACKET_BIN_CACHE_DIR'));
  assert.ok(readme.includes('SHA256SUMS'));
  assert.ok(readme.includes('npm install --save-dev --save-exact promptpacket@0.2.0'));
  assert.ok(readme.includes('promptpacket --version'));
});

test('bin entry is an executable Node ESM script that only delegates to lib', () => {
  const binPath = path.join(REPO_ROOT, 'npm', 'bin', 'promptpacket.js');
  const source = fs
    .readFileSync(binPath, 'utf8')
    .replaceAll('\r\n', '\n');
  assert.ok(source.startsWith('#!/usr/bin/env node\n'));
  assert.match(source, /from '\.\.\/lib\/main\.js'/);
  assert.ok(!/redact|capture/i.test(source), 'wrapper bin must not implement capture/redaction');
});

test('wrapper library never reimplements capture or redaction', () => {
  const libDir = path.join(REPO_ROOT, 'npm', 'lib');
  for (const entry of fs.readdirSync(libDir)) {
    const source = fs.readFileSync(path.join(libDir, entry), 'utf8');
    assert.ok(
      !/function\s+redact|redactionRules|captureSession/i.test(source),
      `${entry} must stay thin (no capture/redaction logic)`,
    );
  }
});
