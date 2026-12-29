// Wrapper entry point: read the package version, resolve/verify/cache the
// matching release binary, then exec it. The wrapper never captures or redacts
// prompts; all behavior lives in the Go binary (ADR 0001).
import fs from 'node:fs';
import { spawn, spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { WrapperError } from './errors.js';
import { resolveReleaseVersion } from './version.js';
import { resolveTarget } from './platform.js';
import { resolveCacheDir } from './cache.js';
import { ensureBinary, verifyBinaryVersion } from './binary.js';
import { forward } from './forward.js';

export const DEFAULT_PACKAGE_JSON_PATH = fileURLToPath(new URL('../package.json', import.meta.url));

export function readPackageVersion(packageJsonPath = DEFAULT_PACKAGE_JSON_PATH) {
  let raw;
  try {
    raw = fs.readFileSync(packageJsonPath, 'utf8');
  } catch {
    throw new WrapperError('could not read npm package metadata (package.json)');
  }
  let pkg;
  try {
    pkg = JSON.parse(raw);
  } catch {
    throw new WrapperError('malformed npm package metadata (package.json)');
  }
  if (!pkg || typeof pkg !== 'object' || typeof pkg.version !== 'string') {
    throw new WrapperError('npm package metadata (package.json) has no version string');
  }
  return pkg.version;
}

export async function main(argv = [], deps = {}) {
  const packageJsonPath = deps.packageJsonPath ?? DEFAULT_PACKAGE_JSON_PATH;
  const packageVersion = deps.packageVersion ?? readPackageVersion(packageJsonPath);
  const version = resolveReleaseVersion(packageVersion);
  const platform = deps.platform ?? process.platform;
  const arch = deps.arch ?? process.arch;
  const target = resolveTarget(platform, arch);
  const cacheDir =
    deps.cacheDir ??
    resolveCacheDir({ platform, env: deps.env ?? process.env, homedir: deps.homedir });
  const ensure = deps.ensureBinary ?? ensureBinary;
  const verifyVersion =
    deps.verifyVersion ??
    ((binaryPath) =>
      verifyBinaryVersion(binaryPath, version, {
        spawnSyncImpl: deps.spawnSyncImpl ?? spawnSync,
      }));

  const { binaryPath } = await ensure({
    version,
    target,
    cacheDir,
    fetchImpl: deps.fetchImpl ?? globalThis.fetch,
    timeoutMs: deps.timeoutMs,
    verifyVersion,
    platform,
  });

  const run = deps.forwardImpl ?? forward;
  return run(binaryPath, argv, {
    spawnImpl: deps.spawnImpl ?? spawn,
    proc: deps.proc ?? process,
  });
}
