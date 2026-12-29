// Per-user cache for the downloaded release binary. The cache lives outside the
// working tree and is keyed by release tag and target (goos_goarch) so two
// pinned versions never collide. PROMPTPACKET_BIN_CACHE_DIR overrides the
// location and must be an absolute path.
import path from 'node:path';
import os from 'node:os';
import { WrapperError } from './errors.js';
import { binaryFileName } from './platform.js';

export const CACHE_DIR_ENV = 'PROMPTPACKET_BIN_CACHE_DIR';

export function resolveCacheDir({
  platform = process.platform,
  env = process.env,
  homedir = os.homedir(),
} = {}) {
  const override = env[CACHE_DIR_ENV];
  if (typeof override === 'string' && override.length > 0) {
    if (!path.isAbsolute(override)) {
      throw new WrapperError(`${CACHE_DIR_ENV} must be an absolute path`);
    }
    return path.resolve(override);
  }

  if (platform === 'win32') {
    const localAppData = env.LOCALAPPDATA;
    const base =
      typeof localAppData === 'string' && localAppData.length > 0 && path.isAbsolute(localAppData)
        ? localAppData
        : path.join(homedir, 'AppData', 'Local');
    return path.join(base, 'promptpacket', 'bin-cache');
  }
  if (platform === 'darwin') {
    return path.join(homedir, 'Library', 'Caches', 'promptpacket', 'bin-cache');
  }
  const xdgCacheHome = env.XDG_CACHE_HOME;
  const base =
    typeof xdgCacheHome === 'string' && xdgCacheHome.length > 0 && path.isAbsolute(xdgCacheHome)
      ? xdgCacheHome
      : path.join(homedir, '.cache');
  return path.join(base, 'promptpacket', 'bin-cache');
}

export function cachePaths(cacheDir, tag, target) {
  const dir = path.join(cacheDir, tag, `${target.goos}_${target.goarch}`);
  const fileName = binaryFileName(target);
  return {
    dir,
    binaryPath: path.join(dir, fileName),
    checksumPath: path.join(dir, `${fileName}.sha256`),
  };
}
