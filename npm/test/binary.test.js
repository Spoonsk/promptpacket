import test from 'node:test';
import assert from 'node:assert/strict';
import fsp from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {
  MAX_SHA256SUMS_BYTES,
  ensureBinary,
  verifyBinaryVersion,
} from '../lib/binary.js';
import { assetName } from '../lib/platform.js';
import { cachePaths } from '../lib/cache.js';
import { sha256Hex } from '../lib/checksum.js';
import { WrapperError } from '../lib/errors.js';

const VERSION = '9.8.7';
const TAG = 'v9.8.7';
const TARGET = { goos: 'linux', goarch: 'amd64' };
const ASSET = assetName(TAG, TARGET);
const BASE_URL = 'https://github.com/Spoonsk/promptpacket/releases/download/v9.8.7';
const SYNTHETIC_BINARY = Buffer.from('synthetic fake release binary bytes (never executed)\n', 'utf8');

async function withTempDir(fn) {
  const dir = await fsp.mkdtemp(path.join(os.tmpdir(), 'promptpacket-binary-'));
  try {
    return await fn(dir);
  } finally {
    await fsp.rm(dir, { recursive: true, force: true });
  }
}

function sumsFor(binary, asset = ASSET) {
  return `${sha256Hex(binary)}  ${asset}\n`;
}

function makeFetch({ sums, binary, statuses = {} }) {
  const calls = [];
  const fetchImpl = async (url) => {
    calls.push(url);
    if (url in statuses) {
      return new Response('error', { status: statuses[url] });
    }
    if (url === `${BASE_URL}/SHA256SUMS`) {
      return new Response(sums, { status: 200 });
    }
    if (url === `${BASE_URL}/${ASSET}`) {
      return new Response(binary, { status: 200 });
    }
    return new Response('not found', { status: 404 });
  };
  fetchImpl.calls = calls;
  return fetchImpl;
}

test('ensureBinary downloads, verifies and caches the matching release binary', async () => {
  await withTempDir(async (dir) => {
    const cacheDir = path.join(dir, 'cache');
    const fetchImpl = makeFetch({ sums: sumsFor(SYNTHETIC_BINARY), binary: SYNTHETIC_BINARY });
    const verifiedPaths = [];
    const result = await ensureBinary({
      version: VERSION,
      target: TARGET,
      cacheDir,
      fetchImpl,
      verifyVersion: async (binaryPath) => {
        verifiedPaths.push(binaryPath);
        return true;
      },
    });
    const paths = cachePaths(cacheDir, TAG, TARGET);
    assert.equal(result.source, 'download');
    assert.equal(result.binaryPath, paths.binaryPath);
    assert.equal(result.asset, ASSET);
    assert.deepEqual(fetchImpl.calls, [`${BASE_URL}/SHA256SUMS`, `${BASE_URL}/${ASSET}`]);
    assert.deepEqual(await fsp.readFile(paths.binaryPath), SYNTHETIC_BINARY);
    assert.equal(
      (await fsp.readFile(paths.checksumPath, 'utf8')).trim(),
      sha256Hex(SYNTHETIC_BINARY),
    );
    assert.equal(verifiedPaths.length, 1);
    assert.notEqual(verifiedPaths[0], paths.binaryPath);
    if (process.platform !== 'win32') {
      const stat = await fsp.stat(paths.binaryPath);
      assert.ok((stat.mode & 0o111) !== 0, 'cached binary must be executable');
    }
    const cacheEntries = await fsp.readdir(paths.dir);
    assert.deepEqual(cacheEntries.sort(), ['promptpacket', 'promptpacket.sha256']);
  });
});

test('ensureBinary reuses a verified cache without network and needs no download', async () => {
  await withTempDir(async (dir) => {
    const cacheDir = path.join(dir, 'cache');
    const firstFetch = makeFetch({ sums: sumsFor(SYNTHETIC_BINARY), binary: SYNTHETIC_BINARY });
    let verifyCalls = 0;
    const verifyVersion = async () => {
      verifyCalls += 1;
      return true;
    };
    await ensureBinary({
      version: VERSION,
      target: TARGET,
      cacheDir,
      fetchImpl: firstFetch,
      verifyVersion,
    });

    const offlineFetch = async () => {
      throw new Error('offline fetch must not be called on a cache hit');
    };
    const second = await ensureBinary({
      version: VERSION,
      target: TARGET,
      cacheDir,
      fetchImpl: offlineFetch,
      verifyVersion,
    });
    assert.equal(second.source, 'cache');
    assert.equal(second.binaryPath, cachePaths(cacheDir, TAG, TARGET).binaryPath);
    assert.equal(verifyCalls, 2);
  });
});

test('ensureBinary rejects malformed, missing or mismatched checksums and leaves no cache entry', async () => {
  await withTempDir(async (dir) => {
    const cases = [
      {
        name: 'malformed sums',
        sums: 'not-a-valid-sha256sums-file\n',
        pattern: /malformed SHA256SUMS/,
      },
      {
        name: 'missing asset entry',
        sums: sumsFor(SYNTHETIC_BINARY, 'promptpacket_v9.8.7_darwin_arm64'),
        pattern: /no entry/,
      },
      {
        name: 'checksum mismatch',
        sums: `${'0'.repeat(64)}  ${ASSET}\n`,
        pattern: /checksum verification failed/,
      },
    ];
    for (const testCase of cases) {
      const cacheDir = path.join(dir, testCase.name.replaceAll(' ', '-'));
      const fetchImpl = makeFetch({ sums: testCase.sums, binary: SYNTHETIC_BINARY });
      let verified = false;
      await assert.rejects(
        () =>
          ensureBinary({
            version: VERSION,
            target: TARGET,
            cacheDir,
            fetchImpl,
            verifyVersion: async () => {
              verified = true;
              return true;
            },
          }),
        (err) => err instanceof WrapperError && testCase.pattern.test(err.message),
      );
      assert.equal(verified, false, `${testCase.name} must not verify an unverified binary`);
      const paths = cachePaths(cacheDir, TAG, TARGET);
      await assert.rejects(() => fsp.stat(paths.binaryPath), { code: 'ENOENT' });
      await assert.rejects(() => fsp.stat(paths.checksumPath), { code: 'ENOENT' });
      const leftovers = await fsp.readdir(paths.dir).catch(() => []);
      assert.deepEqual(leftovers, [], `${testCase.name} must clean temp files`);
    }
  });
});

test('ensureBinary fails closed on HTTP errors, offline without cache and timeouts', async () => {
  await withTempDir(async (dir) => {
    const cacheDir = path.join(dir, 'cache');
    const sumsUrl = `${BASE_URL}/SHA256SUMS`;
    const assetUrl = `${BASE_URL}/${ASSET}`;

    const sums404 = makeFetch({
      sums: sumsFor(SYNTHETIC_BINARY),
      binary: SYNTHETIC_BINARY,
      statuses: { [sumsUrl]: 404 },
    });
    await assert.rejects(
      () =>
        ensureBinary({
          version: VERSION,
          target: TARGET,
          cacheDir,
          fetchImpl: sums404,
          verifyVersion: async () => true,
        }),
      /failed to download SHA256SUMS: HTTP 404/,
    );

    const asset404 = makeFetch({
      sums: sumsFor(SYNTHETIC_BINARY),
      binary: SYNTHETIC_BINARY,
      statuses: { [assetUrl]: 404 },
    });
    await assert.rejects(
      () =>
        ensureBinary({
          version: VERSION,
          target: TARGET,
          cacheDir,
          fetchImpl: asset404,
          verifyVersion: async () => true,
        }),
      new RegExp(`failed to download ${ASSET}: HTTP 404`),
    );

    const offlineFetch = async () => {
      throw new TypeError('fetch failed');
    };
    await assert.rejects(
      () =>
        ensureBinary({
          version: VERSION,
          target: TARGET,
          cacheDir: path.join(dir, 'empty-cache'),
          fetchImpl: offlineFetch,
          verifyVersion: async () => true,
        }),
      (err) => err instanceof WrapperError && /network error/.test(err.message),
    );

    const hangingFetch = (_url, { signal }) =>
      new Promise((_resolve, reject) => {
        signal.addEventListener('abort', () => {
          const err = new Error('aborted');
          err.name = 'AbortError';
          reject(err);
        });
      });
    await assert.rejects(
      () =>
        ensureBinary({
          version: VERSION,
          target: TARGET,
          cacheDir: path.join(dir, 'timeout-cache'),
          fetchImpl: hangingFetch,
          timeoutMs: 20,
          verifyVersion: async () => true,
        }),
      /timed out/,
    );

    const hugeSumsFetch = async () =>
      new Response('x'.repeat(MAX_SHA256SUMS_BYTES + 64), { status: 200 });
    await assert.rejects(
      () =>
        ensureBinary({
          version: VERSION,
          target: TARGET,
          cacheDir: path.join(dir, 'huge-cache'),
          fetchImpl: hugeSumsFetch,
          verifyVersion: async () => true,
        }),
      /exceeds the allowed size/,
    );
  });
});

test('ensureBinary refuses a downloaded binary whose version output mismatches', async () => {
  await withTempDir(async (dir) => {
    const cacheDir = path.join(dir, 'cache');
    const fetchImpl = makeFetch({ sums: sumsFor(SYNTHETIC_BINARY), binary: SYNTHETIC_BINARY });
    await assert.rejects(
      () =>
        ensureBinary({
          version: VERSION,
          target: TARGET,
          cacheDir,
          fetchImpl,
          verifyVersion: async () => {
            throw new WrapperError('promptpacket release binary version mismatch: expected promptpacket v9.8.7');
          },
        }),
      /version mismatch/,
    );
    const paths = cachePaths(cacheDir, TAG, TARGET);
    await assert.rejects(() => fsp.stat(paths.binaryPath), { code: 'ENOENT' });
    await assert.rejects(() => fsp.stat(paths.checksumPath), { code: 'ENOENT' });
    assert.deepEqual(await fsp.readdir(paths.dir), []);
  });
});

test('ensureBinary replaces a corrupt cached binary on a verified download and refuses offline', async () => {
  await withTempDir(async (dir) => {
    const cacheDir = path.join(dir, 'cache');
    const paths = cachePaths(cacheDir, TAG, TARGET);
    const verifyVersion = async () => true;
    await ensureBinary({
      version: VERSION,
      target: TARGET,
      cacheDir,
      fetchImpl: makeFetch({ sums: sumsFor(SYNTHETIC_BINARY), binary: SYNTHETIC_BINARY }),
      verifyVersion,
    });

    await fsp.writeFile(paths.binaryPath, Buffer.from('tampered cache bytes'));
    const offlineFetch = async () => {
      throw new TypeError('fetch failed');
    };
    await assert.rejects(
      () =>
        ensureBinary({
          version: VERSION,
          target: TARGET,
          cacheDir,
          fetchImpl: offlineFetch,
          verifyVersion,
        }),
      (err) => err instanceof WrapperError && /network error/.test(err.message),
    );
    // Corrupt entry was removed rather than executed.
    await assert.rejects(() => fsp.stat(paths.binaryPath), { code: 'ENOENT' });

    const onlineFetch = makeFetch({ sums: sumsFor(SYNTHETIC_BINARY), binary: SYNTHETIC_BINARY });
    const repaired = await ensureBinary({
      version: VERSION,
      target: TARGET,
      cacheDir,
      fetchImpl: onlineFetch,
      verifyVersion,
    });
    assert.equal(repaired.source, 'download');
    assert.deepEqual(await fsp.readFile(paths.binaryPath), SYNTHETIC_BINARY);
  });
});

test('ensureBinary refuses a cached binary that fails version verification and removes it', async () => {
  await withTempDir(async (dir) => {
    const cacheDir = path.join(dir, 'cache');
    const paths = cachePaths(cacheDir, TAG, TARGET);
    await ensureBinary({
      version: VERSION,
      target: TARGET,
      cacheDir,
      fetchImpl: makeFetch({ sums: sumsFor(SYNTHETIC_BINARY), binary: SYNTHETIC_BINARY }),
      verifyVersion: async () => true,
    });

    const fetchImpl = makeFetch({ sums: sumsFor(SYNTHETIC_BINARY), binary: SYNTHETIC_BINARY });
    await assert.rejects(
      () =>
        ensureBinary({
          version: VERSION,
          target: TARGET,
          cacheDir,
          fetchImpl,
          verifyVersion: async (binaryPath) => {
            assert.equal(binaryPath, paths.binaryPath);
            throw new WrapperError('promptpacket release binary version mismatch: expected promptpacket v9.8.7');
          },
        }),
      /version mismatch/,
    );
    assert.equal(fetchImpl.calls.length, 0, 'cached version mismatch must fail closed without network');
    await assert.rejects(() => fsp.stat(paths.binaryPath), { code: 'ENOENT' });
    await assert.rejects(() => fsp.stat(paths.checksumPath), { code: 'ENOENT' });

    // A subsequent run can download and cache a verified binary cleanly.
    const repaired = await ensureBinary({
      version: VERSION,
      target: TARGET,
      cacheDir,
      fetchImpl: makeFetch({ sums: sumsFor(SYNTHETIC_BINARY), binary: SYNTHETIC_BINARY }),
      verifyVersion: async () => true,
    });
    assert.equal(repaired.source, 'download');
  });
});

test('ensureBinary validates inputs (version, target, cache directory)', async () => {
  await withTempDir(async (dir) => {
    await assert.rejects(
      () =>
        ensureBinary({
          version: '0.2.0+build',
          target: TARGET,
          cacheDir: path.join(dir, 'cache'),
        }),
      WrapperError,
    );
    await assert.rejects(
      () => ensureBinary({ version: VERSION, target: null, cacheDir: path.join(dir, 'cache') }),
      WrapperError,
    );
    await assert.rejects(
      () => ensureBinary({ version: VERSION, target: TARGET, cacheDir: 'relative/cache' }),
      /absolute path/,
    );
  });
});

test('verifyBinaryVersion compares exact output and fails closed on errors', () => {
  let captured;
  const ok = verifyBinaryVersion('/fake/path', VERSION, {
    spawnSyncImpl: (binary, args, options) => {
      captured = { binary, args, options };
      return { status: 0, stdout: 'promptpacket v9.8.7\n', stderr: '' };
    },
  });
  assert.equal(ok, true);
  assert.equal(captured.binary, '/fake/path');
  assert.deepEqual(captured.args, ['--version']);
  assert.equal(captured.options.stdio[0], 'ignore');

  assert.throws(
    () =>
      verifyBinaryVersion('/fake/path', VERSION, {
        spawnSyncImpl: () => ({ status: 0, stdout: 'promptpacket v0.2.0\n', stderr: '' }),
      }),
    /version mismatch/,
  );
  assert.throws(
    () =>
      verifyBinaryVersion('/fake/path', VERSION, {
        spawnSyncImpl: () => ({ status: 1, stdout: '', stderr: '' }),
      }),
    /exited non-zero/,
  );
  assert.throws(
    () =>
      verifyBinaryVersion('/fake/path', VERSION, {
        spawnSyncImpl: () => ({ status: null, error: { code: 'ETIMEDOUT' }, stdout: '', stderr: '' }),
      }),
    /ETIMEDOUT/,
  );
  assert.throws(
    () =>
      verifyBinaryVersion('/fake/path', VERSION, {
        spawnSyncImpl: () => {
          throw new Error('boom');
        },
      }),
    WrapperError,
  );
});
