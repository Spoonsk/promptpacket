import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import fsp from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {
  checksumForAsset,
  checksumsEqual,
  isSha256Hex,
  parseSha256Sums,
  sha256FileHex,
  sha256Hex,
} from '../lib/checksum.js';
import { WrapperError } from '../lib/errors.js';

const HASH_A = 'a'.repeat(64);
const HASH_B = '0123456789abcdef'.repeat(4);

test('parseSha256Sums parses sorted entries and tolerates CRLF/blank lines', () => {
  const text = `${HASH_A}  promptpacket_v0.2.0_linux_amd64\r\n${HASH_B.toUpperCase()}  promptpacket_v0.2.0_windows_amd64.exe\r\n\r\n`;
  const entries = parseSha256Sums(text);
  assert.equal(entries.size, 2);
  assert.equal(entries.get('promptpacket_v0.2.0_linux_amd64'), HASH_A);
  assert.equal(entries.get('promptpacket_v0.2.0_windows_amd64.exe'), HASH_B);
  assert.equal(
    checksumForAsset(text, 'promptpacket_v0.2.0_linux_amd64'),
    HASH_A,
  );
});

test('parseSha256Sums fails closed on malformed, unsafe or duplicate lines', () => {
  const invalid = [
    '',
    '\n\n',
    `${HASH_A} promptpacket_v0.2.0_linux_amd64\n`, // single space
    `${HASH_A}\tpromptpacket_v0.2.0_linux_amd64\n`,
    `${'z'.repeat(64)}  promptpacket_v0.2.0_linux_amd64\n`,
    `${HASH_A.slice(1)}  promptpacket_v0.2.0_linux_amd64\n`,
    `${HASH_A}  ../promptpacket_v0.2.0_linux_amd64\n`,
    `${HASH_A}  dir/promptpacket_v0.2.0_linux_amd64\n`,
    `${HASH_A}  promptpacket_v0.2.0_linux_amd64\n${HASH_B}  promptpacket_v0.2.0_linux_amd64\n`,
    `${HASH_A}  promptpacket_v0.2.0_linux_amd64\0\n`,
    `not a checksum file\n`,
  ];
  for (const text of invalid) {
    assert.throws(
      () => parseSha256Sums(text),
      (err) => err instanceof WrapperError,
      `expected rejection for ${JSON.stringify(text)}`,
    );
  }
});

test('checksumForAsset rejects a missing asset entry', () => {
  const text = `${HASH_A}  promptpacket_v0.2.0_linux_amd64\n`;
  assert.throws(
    () => checksumForAsset(text, 'promptpacket_v0.2.0_linux_arm64'),
    (err) => err instanceof WrapperError && /no entry/.test(err.message),
  );
});

test('sha256Hex and sha256FileHex produce standard SHA-256 digests', async () => {
  const data = Buffer.from('synthetic wrapper test payload\n', 'utf8');
  const { createHash } = await import('node:crypto');
  const canonical = createHash('sha256').update(data).digest('hex');
  assert.equal(sha256Hex(data), canonical);

  const dir = await fsp.mkdtemp(path.join(os.tmpdir(), 'promptpacket-checksum-'));
  try {
    const file = path.join(dir, 'payload.bin');
    await fsp.writeFile(file, data);
    assert.equal(await sha256FileHex(file), canonical);
  } finally {
    await fsp.rm(dir, { recursive: true, force: true });
  }
});

test('checksumsEqual compares lowercase/uppercase hashes and rejects malformed values', () => {
  assert.equal(isSha256Hex(HASH_A), true);
  assert.equal(isSha256Hex(HASH_A.toUpperCase()), true);
  assert.equal(isSha256Hex('a'.repeat(63)), false);
  assert.equal(isSha256Hex('g'.repeat(64)), false);
  assert.equal(checksumsEqual(HASH_A, HASH_A), true);
  assert.equal(checksumsEqual(HASH_A, HASH_A.toUpperCase()), true);
  assert.equal(checksumsEqual(HASH_A, HASH_B), false);
  assert.equal(checksumsEqual(HASH_A, 'not-a-hash'), false);
  assert.equal(checksumsEqual(undefined, HASH_A), false);
});

test('sha256FileHex rejects a missing file', async () => {
  const missing = path.join(os.tmpdir(), `promptpacket-missing-${process.pid}-${Date.now()}`);
  assert.equal(fs.existsSync(missing), false);
  await assert.rejects(() => sha256FileHex(missing));
});
