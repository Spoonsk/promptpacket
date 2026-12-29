import test from 'node:test';
import assert from 'node:assert/strict';
import fsp from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { DEFAULT_PACKAGE_JSON_PATH, main, readPackageVersion } from '../lib/main.js';
import { DEV_PACKAGE_VERSION } from '../lib/version.js';
import { WrapperError } from '../lib/errors.js';

async function withTempDir(fn) {
  const dir = await fsp.mkdtemp(path.join(os.tmpdir(), 'promptpacket-main-'));
  try {
    return await fn(dir);
  } finally {
    await fsp.rm(dir, { recursive: true, force: true });
  }
}

test('readPackageVersion reads the checked-in package version', () => {
  assert.equal(readPackageVersion(DEFAULT_PACKAGE_JSON_PATH), DEV_PACKAGE_VERSION);
});

test('readPackageVersion fails closed on missing or malformed metadata', async () => {
  await withTempDir(async (dir) => {
    assert.throws(
      () => readPackageVersion(path.join(dir, 'missing.json')),
      (err) => err instanceof WrapperError && /could not read/.test(err.message),
    );
    const malformed = path.join(dir, 'malformed.json');
    await fsp.writeFile(malformed, '{not json');
    assert.throws(
      () => readPackageVersion(malformed),
      (err) => err instanceof WrapperError && /malformed/.test(err.message),
    );
    const noVersion = path.join(dir, 'no-version.json');
    await fsp.writeFile(noVersion, JSON.stringify({ name: 'promptpacket' }));
    assert.throws(
      () => readPackageVersion(noVersion),
      (err) => err instanceof WrapperError && /no version/.test(err.message),
    );
  });
});

test('main resolves the target, ensures the binary and forwards args and exit code', async () => {
  await withTempDir(async (dir) => {
    const packageJsonPath = path.join(dir, 'package.json');
    await fsp.writeFile(packageJsonPath, JSON.stringify({ name: 'promptpacket', version: '9.8.7' }));
    const cacheDir = path.join(dir, 'cache');
    const ensureCalls = [];
    const forwardCalls = [];
    const code = await main(['init', '--dry-run'], {
      packageJsonPath,
      platform: 'linux',
      arch: 'x64',
      env: {},
      homedir: dir,
      cacheDir,
      ensureBinary: async (options) => {
        ensureCalls.push(options);
        return { binaryPath: '/cache/promptpacket', source: 'cache' };
      },
      spawnSyncImpl: () => ({ status: 0, stdout: 'promptpacket v9.8.7\n', stderr: '' }),
      forwardImpl: async (binaryPath, args, options) => {
        forwardCalls.push({ binaryPath, args, options });
        return 42;
      },
    });
    assert.equal(code, 42);
    assert.equal(ensureCalls.length, 1);
    assert.equal(ensureCalls[0].version, '9.8.7');
    assert.deepEqual(ensureCalls[0].target, { goos: 'linux', goarch: 'amd64' });
    assert.equal(ensureCalls[0].cacheDir, cacheDir);
    assert.equal(typeof ensureCalls[0].verifyVersion, 'function');
    const verified = await ensureCalls[0].verifyVersion('/cache/promptpacket');
    assert.equal(verified, true);
    assert.equal(forwardCalls.length, 1);
    assert.equal(forwardCalls[0].binaryPath, '/cache/promptpacket');
    assert.deepEqual(forwardCalls[0].args, ['init', '--dry-run']);
  });
});

test('main uses the default cache dir from the platform when cacheDir is not passed', async () => {
  const captured = {};
  const override = path.join(os.tmpdir(), 'promptpacket-test-cache');
  await main(['--help'], {
    packageVersion: '9.8.7',
    platform: 'linux',
    arch: 'arm64',
    env: { PROMPTPACKET_BIN_CACHE_DIR: override },
    ensureBinary: async (options) => {
      captured.options = options;
      return { binaryPath: '/bin', source: 'download' };
    },
    forwardImpl: async () => 0,
  });
  assert.equal(captured.options.version, '9.8.7');
  assert.deepEqual(captured.options.target, { goos: 'linux', goarch: 'arm64' });
  assert.equal(captured.options.cacheDir, override);
});

test('main default version verification uses the binary --version output', async () => {
  let spawnCall;
  await main(['--version'], {
    packageVersion: '9.8.7',
    platform: 'linux',
    arch: 'x64',
    env: {},
    homedir: '/tmp',
    ensureBinary: async (options) => {
      await options.verifyVersion('/cache/promptpacket');
      return { binaryPath: '/cache/promptpacket', source: 'cache' };
    },
    spawnSyncImpl: (binary, args, options) => {
      spawnCall = { binary, args, options };
      return { status: 0, stdout: 'promptpacket v9.8.7\n', stderr: '' };
    },
    forwardImpl: async () => 0,
  });
  assert.equal(spawnCall.binary, '/cache/promptpacket');
  assert.deepEqual(spawnCall.args, ['--version']);
});

test('main fails closed on development placeholder versions and unsupported platforms', async () => {
  await assert.rejects(
    () =>
      main([], {
        packageVersion: DEV_PACKAGE_VERSION,
        platform: 'linux',
        arch: 'x64',
        ensureBinary: async () => {
          throw new Error('ensureBinary must not be called for a dev placeholder');
        },
      }),
    (err) => err instanceof WrapperError && /development placeholder/.test(err.message),
  );

  await assert.rejects(
    () =>
      main([], {
        packageVersion: '9.8.7',
        platform: 'freebsd',
        arch: 'x64',
        ensureBinary: async () => {
          throw new Error('ensureBinary must not be called for an unsupported platform');
        },
      }),
    (err) => err instanceof WrapperError && /unsupported platform/.test(err.message),
  );
});
