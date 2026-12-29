// Resolve the matching verified release binary from the per-user cache or the
// GitHub Release. Downloads are verified against the release SHA256SUMS before
// anything is cached or executed; a cached binary is re-verified against its
// cached checksum and its `--version` output on every run. All failures fail
// closed (never execute an unverified or mismatched binary).
import crypto from 'node:crypto';
import fs from 'node:fs';
import fsp from 'node:fs/promises';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { Readable, Transform } from 'node:stream';
import { pipeline } from 'node:stream/promises';
import { WrapperError } from './errors.js';
import { assetName } from './platform.js';
import { cachePaths } from './cache.js';
import {
  expectedVersionLine,
  parseDistributionVersion,
  releaseAssetsBaseUrl,
  tagFromDistributionVersion,
} from './version.js';
import {
  checksumForAsset,
  checksumsEqual,
  isSha256Hex,
  sha256FileHex,
} from './checksum.js';

export const MAX_SHA256SUMS_BYTES = 64 * 1024;
export const MAX_BINARY_BYTES = 256 * 1024 * 1024;
export const DEFAULT_TIMEOUT_MS = 120_000;
export const VERSION_CHECK_TIMEOUT_MS = 15_000;

function safeErrorCode(code) {
  return typeof code === 'string' && /^[A-Za-z0-9_-]{1,32}$/.test(code) ? code : 'unknown';
}

function isTimeoutOrAbort(err) {
  return Boolean(
    err &&
      (err.name === 'AbortError' ||
        err.name === 'TimeoutError' ||
        err.code === 'ABORT_ERR' ||
        err.code === 'UND_ERR_ABORTED'),
  );
}

function downloadFailure(label, err) {
  if (err instanceof WrapperError) {
    return err;
  }
  if (isTimeoutOrAbort(err)) {
    return new WrapperError(`failed to download ${label}: timed out`);
  }
  return new WrapperError(`failed to download ${label}: network error`);
}

export function verifyBinaryVersion(binaryPath, version, { spawnSyncImpl = spawnSync } = {}) {
  const expected = expectedVersionLine(version);
  let result;
  try {
    result = spawnSyncImpl(binaryPath, ['--version'], {
      encoding: 'utf8',
      timeout: VERSION_CHECK_TIMEOUT_MS,
      windowsHide: true,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
  } catch {
    throw new WrapperError('failed to verify promptpacket release binary version: could not start binary');
  }
  if (!result) {
    throw new WrapperError('failed to verify promptpacket release binary version: no result');
  }
  if (result.error) {
    throw new WrapperError(
      `failed to execute promptpacket release binary version check (${safeErrorCode(result.error.code)})`,
    );
  }
  if (result.status !== 0) {
    throw new WrapperError('promptpacket release binary version check exited non-zero');
  }
  const output = typeof result.stdout === 'string' ? result.stdout.trim() : '';
  if (output !== expected) {
    throw new WrapperError(`promptpacket release binary version mismatch: expected ${expected}`);
  }
  return true;
}

async function fetchResponse(url, fetchImpl, controller, label) {
  let response;
  try {
    response = await fetchImpl(url, { signal: controller.signal, redirect: 'follow' });
  } catch (err) {
    throw downloadFailure(label, err);
  }
  if (!response || typeof response !== 'object') {
    throw new WrapperError(`failed to download ${label}: invalid response`);
  }
  if (!response.ok) {
    const status = typeof response.status === 'number' ? response.status : 'unknown';
    throw new WrapperError(`failed to download ${label}: HTTP ${status}`);
  }
  return response;
}

async function fetchTextBounded(url, label, maxBytes, { fetchImpl, timeoutMs }) {
  if (typeof fetchImpl !== 'function') {
    throw new WrapperError('no fetch implementation available to download promptpacket release binaries');
  }
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  try {
    const response = await fetchResponse(url, fetchImpl, controller, label);
    if (response.body && typeof response.body.getReader === 'function') {
      const reader = response.body.getReader();
      const chunks = [];
      let total = 0;
      try {
        for (;;) {
          const { done, value } = await reader.read();
          if (done) {
            break;
          }
          total += value.byteLength;
          if (total > maxBytes) {
            try {
              await reader.cancel();
            } catch {
              /* ignore cancel failure */
            }
            throw new WrapperError(`${label} exceeds the allowed size`);
          }
          chunks.push(Buffer.from(value));
        }
      } catch (err) {
        if (err instanceof WrapperError) {
          throw err;
        }
        throw downloadFailure(label, err);
      }
      return Buffer.concat(chunks).toString('utf8');
    }
    if (typeof response.arrayBuffer === 'function') {
      let buffer;
      try {
        buffer = Buffer.from(await response.arrayBuffer());
      } catch (err) {
        throw downloadFailure(label, err);
      }
      if (buffer.byteLength > maxBytes) {
        throw new WrapperError(`${label} exceeds the allowed size`);
      }
      return buffer.toString('utf8');
    }
    throw new WrapperError(`failed to download ${label}: response has no body`);
  } finally {
    clearTimeout(timer);
  }
}

async function downloadBinaryToTemp({ url, asset, tempPath, fetchImpl, timeoutMs }) {
  if (typeof fetchImpl !== 'function') {
    throw new WrapperError('no fetch implementation available to download promptpacket release binaries');
  }
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  try {
    const response = await fetchResponse(url, fetchImpl, controller, asset);
    if (!response.body || typeof response.body.getReader !== 'function') {
      throw new WrapperError(`failed to download ${asset}: response has no body`);
    }
    const hash = crypto.createHash('sha256');
    let total = 0;
    const counter = new Transform({
      transform(chunk, _encoding, callback) {
        total += chunk.length;
        if (total > MAX_BINARY_BYTES) {
          callback(new WrapperError(`${asset} exceeds the allowed download size`));
          return;
        }
        hash.update(chunk);
        callback(null, chunk);
      },
    });
    let webStream;
    try {
      webStream = Readable.fromWeb(response.body);
    } catch {
      throw new WrapperError(`failed to read ${asset} response`);
    }
    const out = fs.createWriteStream(tempPath, { mode: 0o600, flags: 'wx' });
    try {
      await pipeline(webStream, counter, out);
    } catch (err) {
      throw downloadFailure(asset, err);
    }
    if (total === 0) {
      throw new WrapperError(`${asset} download was empty`);
    }
    return hash.digest('hex');
  } finally {
    clearTimeout(timer);
  }
}

async function inspectCache(paths) {
  let expectedRaw;
  try {
    expectedRaw = await fsp.readFile(paths.checksumPath, 'utf8');
  } catch (err) {
    if (err && err.code === 'ENOENT') {
      return { state: 'missing' };
    }
    return { state: 'corrupt' };
  }
  const expected = expectedRaw.trim();
  if (!isSha256Hex(expected)) {
    return { state: 'corrupt' };
  }
  let actual;
  try {
    actual = await sha256FileHex(paths.binaryPath);
  } catch (err) {
    if (err && err.code === 'ENOENT') {
      return { state: 'missing' };
    }
    return { state: 'corrupt' };
  }
  if (!checksumsEqual(actual, expected)) {
    return { state: 'corrupt' };
  }
  return { state: 'hit', hash: actual.toLowerCase() };
}

async function removeCacheEntry(paths) {
  await Promise.allSettled([
    fsp.rm(paths.checksumPath, { force: true }),
    fsp.rm(paths.binaryPath, { force: true }),
  ]);
}

function tempFileName(parentDir, prefix) {
  return path.join(parentDir, `${prefix}-${process.pid}-${crypto.randomBytes(6).toString('hex')}`);
}

async function renameReplacing(tempPath, targetPath) {
  try {
    await fsp.rename(tempPath, targetPath);
    return;
  } catch (err) {
    // On Windows rename cannot replace an existing file; fall back to remove
    // then rename (both paths are inside our cache directory).
    if (process.platform !== 'win32' && err.code !== 'EEXIST' && err.code !== 'EPERM') {
      throw err;
    }
    await fsp.rm(targetPath, { force: true });
    await fsp.rename(tempPath, targetPath);
  }
}

async function writeChecksumRecord(checksumPath, hash) {
  const tempPath = tempFileName(path.dirname(checksumPath), '.checksum');
  try {
    await fsp.writeFile(tempPath, `${hash}\n`, { encoding: 'utf8', mode: 0o600, flags: 'wx' });
    await renameReplacing(tempPath, checksumPath);
  } catch (err) {
    await fsp.rm(tempPath, { force: true });
    throw err;
  }
}

async function placeVerifiedBinary({ tempPath, paths, expectedHash, target }) {
  let existingHash = null;
  try {
    existingHash = await sha256FileHex(paths.binaryPath);
  } catch (err) {
    if (!err || err.code !== 'ENOENT') {
      existingHash = null;
    }
  }

  if (existingHash !== null && checksumsEqual(existingHash, expectedHash)) {
    await fsp.rm(tempPath, { force: true });
  } else {
    if (process.platform !== 'win32' && target.goos !== 'windows') {
      await fsp.chmod(tempPath, 0o755);
    }
    await renameReplacing(tempPath, paths.binaryPath);
  }
  await writeChecksumRecord(paths.checksumPath, expectedHash);
  return paths.binaryPath;
}

export async function ensureBinary({
  version,
  target,
  cacheDir,
  fetchImpl = globalThis.fetch,
  timeoutMs = DEFAULT_TIMEOUT_MS,
  verifyVersion,
  platform = process.platform,
} = {}) {
  parseDistributionVersion(version);
  if (!target || typeof target.goos !== 'string' || typeof target.goarch !== 'string') {
    throw new WrapperError('missing release target for promptpacket binary resolution');
  }
  if (typeof cacheDir !== 'string' || cacheDir.length === 0 || !path.isAbsolute(cacheDir)) {
    throw new WrapperError('cache directory must be an absolute path');
  }
  const tag = tagFromDistributionVersion(version);
  const asset = assetName(tag, target);
  const paths = cachePaths(cacheDir, tag, target);
  const verify = verifyVersion ?? ((binaryPath) => verifyBinaryVersion(binaryPath, version));

  const cached = await inspectCache(paths);
  if (cached.state === 'hit') {
    try {
      await verify(paths.binaryPath);
      return { binaryPath: paths.binaryPath, source: 'cache', asset };
    } catch (err) {
      // A checksum-valid cache entry that fails version verification is
      // wrong/corrupt: fail closed, remove the entry so the next run can
      // download a verified binary, and never execute it.
      await removeCacheEntry(paths);
      if (err instanceof WrapperError) {
        throw err;
      }
      throw new WrapperError(
        'cached promptpacket binary failed verification; removed the cache entry, retry to download',
      );
    }
  } else if (cached.state === 'corrupt') {
    await removeCacheEntry(paths);
  }

  const baseUrl = releaseAssetsBaseUrl(version);
  const sumsText = await fetchTextBounded(
    `${baseUrl}/SHA256SUMS`,
    'SHA256SUMS',
    MAX_SHA256SUMS_BYTES,
    { fetchImpl, timeoutMs },
  );
  const expectedHash = checksumForAsset(sumsText, asset);

  await fsp.mkdir(paths.dir, { recursive: true, mode: 0o700 });
  const tempPath = tempFileName(paths.dir, '.download');
  try {
    const actualHash = await downloadBinaryToTemp({
      url: `${baseUrl}/${asset}`,
      asset,
      tempPath,
      fetchImpl,
      timeoutMs,
    });
    if (!checksumsEqual(actualHash, expectedHash)) {
      throw new WrapperError(`checksum verification failed for ${asset}`);
    }
    if (platform !== 'win32' && target.goos !== 'windows') {
      await fsp.chmod(tempPath, 0o755);
    }
    await verify(tempPath);
    const binaryPath = await placeVerifiedBinary({
      tempPath,
      paths,
      expectedHash,
      target,
    });
    return { binaryPath, source: 'download', asset };
  } catch (err) {
    await fsp.rm(tempPath, { force: true });
    if (err instanceof WrapperError) {
      throw err;
    }
    throw new WrapperError('failed to cache the verified promptpacket release binary');
  }
}
