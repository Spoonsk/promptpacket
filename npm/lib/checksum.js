// Strict SHA256SUMS parsing and SHA-256 helpers. The release workflow writes
// sorted `<sha256>  <asset>` basename lines compatible with `sha256sum -c`.
// Parsing fails closed on malformed lines, duplicates, paths or missing assets.
import crypto from 'node:crypto';
import fs from 'node:fs';
import { WrapperError } from './errors.js';

const HASH_RE = /^[0-9a-fA-F]{64}$/;
const ASSET_NAME_RE = /^[A-Za-z0-9._-]+$/;

export function isSha256Hex(value) {
  return typeof value === 'string' && HASH_RE.test(value);
}

export function parseSha256Sums(text) {
  if (typeof text !== 'string') {
    throw new WrapperError('malformed SHA256SUMS: expected text');
  }
  if (text.includes('\0')) {
    throw new WrapperError('malformed SHA256SUMS: unexpected NUL byte');
  }
  const entries = new Map();
  for (const line of text.split(/\r?\n/)) {
    if (line === '') {
      continue;
    }
    const match = /^([0-9a-fA-F]{64}) {2}([A-Za-z0-9._-]+)$/.exec(line);
    if (!match) {
      throw new WrapperError('malformed SHA256SUMS: line is not "<sha256>  <asset>"');
    }
    const hash = match[1].toLowerCase();
    const name = match[2];
    if (name === '.' || name === '..' || !ASSET_NAME_RE.test(name)) {
      throw new WrapperError('malformed SHA256SUMS: asset name is not a safe basename');
    }
    if (entries.has(name)) {
      throw new WrapperError(`malformed SHA256SUMS: duplicate entry for ${name}`);
    }
    entries.set(name, hash);
  }
  if (entries.size === 0) {
    throw new WrapperError('malformed SHA256SUMS: no entries');
  }
  return entries;
}

export function checksumForAsset(text, asset) {
  if (!ASSET_NAME_RE.test(asset) || asset === '.' || asset === '..') {
    throw new WrapperError('invalid release asset name');
  }
  const entries = parseSha256Sums(text);
  const expected = entries.get(asset);
  if (expected === undefined) {
    throw new WrapperError(`SHA256SUMS has no entry for ${asset}`);
  }
  return expected;
}

export function sha256Hex(data) {
  return crypto.createHash('sha256').update(data).digest('hex');
}

export function sha256FileHex(filePath) {
  return new Promise((resolve, reject) => {
    const hash = crypto.createHash('sha256');
    const stream = fs.createReadStream(filePath);
    stream.on('error', reject);
    stream.on('data', (chunk) => hash.update(chunk));
    stream.on('end', () => resolve(hash.digest('hex')));
  });
}

export function checksumsEqual(a, b) {
  if (!isSha256Hex(a) || !isSha256Hex(b)) {
    return false;
  }
  const left = Buffer.from(a.toLowerCase(), 'hex');
  const right = Buffer.from(b.toLowerCase(), 'hex');
  return crypto.timingSafeEqual(left, right);
}
