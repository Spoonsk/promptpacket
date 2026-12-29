import test from 'node:test';
import assert from 'node:assert/strict';
import os from 'node:os';
import path from 'node:path';
import { CACHE_DIR_ENV, cachePaths, resolveCacheDir } from '../lib/cache.js';
import { WrapperError } from '../lib/errors.js';

test('default cache directories are per-user, platform-specific and outside the working tree', () => {
  const homedir = path.join(os.tmpdir(), 'promptpacket-fake-home');

  const linuxDefault = resolveCacheDir({ platform: 'linux', env: {}, homedir });
  assert.equal(linuxDefault, path.join(homedir, '.cache', 'promptpacket', 'bin-cache'));
  assert.ok(path.isAbsolute(linuxDefault));

  const linuxXdg = resolveCacheDir({
    platform: 'linux',
    env: { XDG_CACHE_HOME: path.join(homedir, 'xdg-cache') },
    homedir,
  });
  assert.equal(
    linuxXdg,
    path.join(homedir, 'xdg-cache', 'promptpacket', 'bin-cache'),
  );

  const linuxRelativeXdg = resolveCacheDir({
    platform: 'linux',
    env: { XDG_CACHE_HOME: 'relative/cache' },
    homedir,
  });
  assert.equal(linuxRelativeXdg, path.join(homedir, '.cache', 'promptpacket', 'bin-cache'));

  const darwin = resolveCacheDir({ platform: 'darwin', env: {}, homedir });
  assert.equal(darwin, path.join(homedir, 'Library', 'Caches', 'promptpacket', 'bin-cache'));

  const win = resolveCacheDir({
    platform: 'win32',
    env: { LOCALAPPDATA: path.join(homedir, 'AppData', 'Local') },
    homedir,
  });
  assert.equal(win, path.join(homedir, 'AppData', 'Local', 'promptpacket', 'bin-cache'));

  const winFallback = resolveCacheDir({ platform: 'win32', env: {}, homedir });
  assert.equal(
    winFallback,
    path.join(homedir, 'AppData', 'Local', 'promptpacket', 'bin-cache'),
  );

  for (const resolved of [linuxDefault, linuxXdg, darwin, win, winFallback]) {
    assert.ok(
      !path.resolve(resolved).startsWith(path.resolve(process.cwd()) + path.sep),
      `cache dir ${resolved} must not be inside the working tree`,
    );
  }
});

test('PROMPTPACKET_BIN_CACHE_DIR overrides the cache location and must be absolute', () => {
  const homedir = path.join(os.tmpdir(), 'promptpacket-fake-home');
  const override = path.join(os.tmpdir(), 'promptpacket-custom-cache');
  for (const platform of ['linux', 'darwin', 'win32']) {
    assert.equal(
      resolveCacheDir({ platform, env: { [CACHE_DIR_ENV]: override }, homedir }),
      override,
    );
  }
  assert.throws(
    () =>
      resolveCacheDir({
        platform: 'linux',
        env: { [CACHE_DIR_ENV]: 'relative/cache' },
        homedir,
      }),
    (err) => err instanceof WrapperError && /absolute path/.test(err.message),
  );
  // Empty override falls back to the platform default.
  assert.equal(
    resolveCacheDir({ platform: 'linux', env: { [CACHE_DIR_ENV]: '' }, homedir }),
    path.join(homedir, '.cache', 'promptpacket', 'bin-cache'),
  );
});

test('cache paths are keyed by release tag and target with stable filenames', () => {
  const cacheDir = path.join(os.tmpdir(), 'promptpacket-cache');
  const linux = cachePaths(cacheDir, 'v0.2.0', { goos: 'linux', goarch: 'amd64' });
  assert.equal(linux.dir, path.join(cacheDir, 'v0.2.0', 'linux_amd64'));
  assert.equal(linux.binaryPath, path.join(linux.dir, 'promptpacket'));
  assert.equal(linux.checksumPath, path.join(linux.dir, 'promptpacket.sha256'));

  const windows = cachePaths(cacheDir, 'v0.2.0-rc.1', { goos: 'windows', goarch: 'arm64' });
  assert.equal(windows.dir, path.join(cacheDir, 'v0.2.0-rc.1', 'windows_arm64'));
  assert.equal(windows.binaryPath, path.join(windows.dir, 'promptpacket.exe'));
  assert.equal(windows.checksumPath, path.join(windows.dir, 'promptpacket.exe.sha256'));

  assert.notEqual(linux.dir, windows.dir);
});
