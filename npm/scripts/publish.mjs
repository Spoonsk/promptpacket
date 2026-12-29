#!/usr/bin/env node
// Publish the npm thin wrapper at the release distribution version (tag minus
// leading "v"). Runs from the release workflow (tag push or manual dispatch)
// after the GitHub Release job; never runs from PRs/forks (same-repo guard in
// the workflow). Fails closed and never prints credentials.
//
// Credentials (resolved here, passed by the workflow via env only):
//   NPM_TOKEN                granular npm token (first publish path)
//   NPM_TRUSTED_PUBLISHING   repository variable set to "true" after the npm
//                            trusted publisher is configured (OIDC path; no
//                            token; requires Node >= 22.14 and npm >= 11.5.1)
// With neither configured the run skips cleanly and loudly (exit 0).
import fs from 'node:fs';
import fsp from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { WrapperError } from '../lib/errors.js';
import {
  DEV_PACKAGE_VERSION,
  PACKAGE_NAME,
  distributionVersionFromTag,
} from '../lib/version.js';

export const DEFAULT_REGISTRY = 'https://registry.npmjs.org/';
export const TOKEN_ENV = 'NPM_TOKEN';
export const TRUSTED_VAR = 'NPM_TRUSTED_PUBLISHING';
const MIN_NODE = { major: 22, minor: 14, patch: 0 };
const MIN_NPM = { major: 11, minor: 5, patch: 1 };

const NPM_DIR = path.resolve(fileURLToPath(new URL('..', import.meta.url)));

const USAGE = `Usage: node npm/scripts/publish.mjs --tag <vX.Y.Z> [--check-only]

Publishes the npm thin wrapper (package ${PACKAGE_NAME}) at the release
distribution version (tag minus leading "v").

Options:
  --tag <vX.Y.Z>   strict release tag (defaults to $TAG)
  --check-only     stage the package, verify packed contents and exit without
                   contacting the registry or publishing (no credentials needed)
  --help           show this help

Environment:
  ${TOKEN_ENV}             npm token secret (env only; never printed)
  ${TRUSTED_VAR}  set to "true" to publish via npm trusted publishing (OIDC)
`;

function safeToken(value) {
  if (typeof value !== 'string' || !/^[A-Za-z0-9._-]{1,64}$/.test(value)) {
    return 'invalid';
  }
  return value;
}

export function sanitizeOutput(text, secrets = []) {
  let output = String(text ?? '');
  for (const secret of secrets) {
    if (typeof secret === 'string' && secret.length > 0) {
      output = output.split(secret).join('[REDACTED:token]');
    }
  }
  return output;
}

function childEnv(env, overrides = {}) {
  const out = {};
  for (const [key, value] of Object.entries(env)) {
    if (typeof value !== 'string') {
      continue;
    }
    const upper = key.toUpperCase();
    if (upper === TOKEN_ENV || upper === 'NODE_AUTH_TOKEN') {
      continue;
    }
    out[key] = value;
  }
  for (const [key, value] of Object.entries(overrides)) {
    out[key] = value;
  }
  return out;
}

function resolveNpmInvocation() {
  if (process.platform === 'win32') {
    const cli = path.join(
      path.dirname(process.execPath),
      'node_modules',
      'npm',
      'bin',
      'npm-cli.js',
    );
    if (fs.existsSync(cli)) {
      return { command: process.execPath, prefix: [cli] };
    }
  }
  return { command: 'npm', prefix: [] };
}

export function defaultRunNpm(args, { cwd, env, timeoutMs = 180_000 } = {}) {
  const invocation = resolveNpmInvocation();
  const result = spawnSync(invocation.command, [...invocation.prefix, ...args], {
    cwd,
    env,
    encoding: 'utf8',
    timeout: timeoutMs,
    windowsHide: true,
  });
  return {
    status: typeof result.status === 'number' ? result.status : null,
    stdout: result.stdout ?? '',
    stderr: result.stderr ?? '',
    error: result.error ?? null,
  };
}

function parseVersionParts(value) {
  const match = /^v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:[-+].*)?$/.exec(String(value ?? '').trim());
  if (!match) {
    return null;
  }
  return {
    major: Number(match[1]),
    minor: Number(match[2]),
    patch: Number(match[3]),
  };
}

function atLeast(parts, minimum) {
  if (!parts) {
    return false;
  }
  for (const key of ['major', 'minor', 'patch']) {
    if (parts[key] > minimum[key]) {
      return true;
    }
    if (parts[key] < minimum[key]) {
      return false;
    }
  }
  return true;
}

function commandFailure(action, result, secrets) {
  if (result.error) {
    return new WrapperError(`${action} could not be started`);
  }
  const detail = sanitizeOutput(`${result.stderr ?? ''}\n${result.stdout ?? ''}`, secrets).trim();
  return new WrapperError(`${action} failed${detail ? `: ${detail}` : ' with a non-zero exit'}`);
}

async function stagePackage({ packageDir, version, tempRoot }) {
  let stageDir;
  try {
    stageDir = await fsp.mkdtemp(path.join(tempRoot, 'promptpacket-npm-publish-'));
  } catch {
    throw new WrapperError('could not create a staging directory for the npm package');
  }
  try {
    const manifestPath = path.join(packageDir, 'package.json');
    let manifest;
    try {
      manifest = JSON.parse(await fsp.readFile(manifestPath, 'utf8'));
    } catch {
      throw new WrapperError('npm/package.json is missing or malformed');
    }
    if (!manifest || typeof manifest !== 'object') {
      throw new WrapperError('npm/package.json is malformed');
    }
    if (manifest.name !== PACKAGE_NAME) {
      throw new WrapperError(`npm/package.json name must be ${PACKAGE_NAME}`);
    }
    if (
      !manifest.bin ||
      typeof manifest.bin !== 'object' ||
      manifest.bin.promptpacket !== 'bin/promptpacket.js'
    ) {
      throw new WrapperError('npm/package.json must expose bin.promptpacket = bin/promptpacket.js');
    }
    if (manifest.license !== 'MIT') {
      throw new WrapperError('npm/package.json license must be MIT');
    }
    if (manifest.private === true) {
      throw new WrapperError('npm/package.json must not be private');
    }
    if (manifest.version !== DEV_PACKAGE_VERSION && manifest.version !== version) {
      throw new WrapperError(
        `npm/package.json version must be ${DEV_PACKAGE_VERSION} or match ${version}`,
      );
    }

    for (const entry of ['README.md', 'LICENSE', 'bin', 'lib']) {
      try {
        await fsp.stat(path.join(packageDir, entry));
      } catch {
        throw new WrapperError(`npm package staging requires ${entry}`);
      }
    }

    const readme = await fsp.readFile(path.join(packageDir, 'README.md'), 'utf8');
    if (readme.trim().length === 0) {
      throw new WrapperError('npm/README.md must not be empty');
    }
    const packageLicense = await fsp.readFile(path.join(packageDir, 'LICENSE'), 'utf8');
    if (packageLicense.trim().length === 0) {
      throw new WrapperError('npm/LICENSE must not be empty');
    }
    const repoLicensePath = path.join(packageDir, '..', 'LICENSE');
    try {
      const repoLicense = await fsp.readFile(repoLicensePath, 'utf8');
      if (normalizeLineEndings(repoLicense) !== normalizeLineEndings(packageLicense)) {
        throw new WrapperError('npm/LICENSE does not match the repository LICENSE');
      }
    } catch (err) {
      if (err instanceof WrapperError) {
        throw err;
      }
      if (!err || err.code !== 'ENOENT') {
        throw new WrapperError('could not verify npm/LICENSE against the repository LICENSE');
      }
    }

    manifest.version = version;
    await fsp.writeFile(
      path.join(stageDir, 'package.json'),
      `${JSON.stringify(manifest, null, 2)}\n`,
      { encoding: 'utf8', mode: 0o644 },
    );
    await fsp.copyFile(path.join(packageDir, 'README.md'), path.join(stageDir, 'README.md'));
    await fsp.copyFile(path.join(packageDir, 'LICENSE'), path.join(stageDir, 'LICENSE'));
    await fsp.cp(path.join(packageDir, 'bin'), path.join(stageDir, 'bin'), { recursive: true });
    await fsp.cp(path.join(packageDir, 'lib'), path.join(stageDir, 'lib'), { recursive: true });

    const expectedFiles = await listFilesRecursive(stageDir);
    for (const required of ['package.json', 'README.md', 'LICENSE', 'bin/promptpacket.js']) {
      if (!expectedFiles.includes(required)) {
        throw new WrapperError(`staged npm package is missing ${required}`);
      }
    }
    return { stageDir, expectedFiles };
  } catch (err) {
    await fsp.rm(stageDir, { recursive: true, force: true });
    if (err instanceof WrapperError) {
      throw err;
    }
    throw new WrapperError('could not stage the npm package');
  }
}

function normalizeLineEndings(text) {
  return String(text).replaceAll('\r\n', '\n');
}

async function listFilesRecursive(root) {
  const out = [];
  async function walk(dir, prefix) {
    const entries = await fsp.readdir(dir, { withFileTypes: true });
    for (const entry of entries) {
      const rel = prefix ? `${prefix}/${entry.name}` : entry.name;
      if (entry.isDirectory()) {
        await walk(path.join(dir, entry.name), rel);
      } else if (entry.isFile()) {
        out.push(rel);
      }
    }
  }
  await walk(root, '');
  return out.sort();
}

async function verifyPackedContents({ stageDir, version, expectedFiles, runNpm, env, secrets }) {
  const result = runNpm(['pack', '--dry-run', '--json'], { cwd: stageDir, env });
  if (result.error || result.status !== 0) {
    throw commandFailure(`npm pack --dry-run for ${PACKAGE_NAME}@${version}`, result, secrets);
  }
  let parsed;
  try {
    parsed = JSON.parse(String(result.stdout ?? '').trim());
  } catch {
    throw new WrapperError('npm pack --dry-run did not return valid JSON');
  }
  const entry = Array.isArray(parsed) ? parsed[0] : parsed;
  if (!entry || typeof entry !== 'object' || entry.version !== version) {
    throw new WrapperError(`npm pack --dry-run version parity check failed for ${version}`);
  }
  const files = Array.isArray(entry.files) ? entry.files : [];
  const packed = new Set(
    files
      .map((file) => (typeof file === 'string' ? file : file && file.path))
      .filter((value) => typeof value === 'string')
      .map((value) => value.replaceAll('\\', '/').replace(/^\.\//, '')),
  );
  for (const required of expectedFiles) {
    if (!packed.has(required)) {
      throw new WrapperError(`npm pack --dry-run is missing expected package file ${required}`);
    }
  }
  for (const file of packed) {
    const allowed =
      file === 'package.json' ||
      file === 'README.md' ||
      file === 'LICENSE' ||
      file.startsWith('bin/') ||
      file.startsWith('lib/');
    if (!allowed) {
      throw new WrapperError(`npm pack --dry-run includes an unexpected file: ${file}`);
    }
  }
  return { files: [...packed].sort() };
}

function interpretExistingVersion(result, version, secrets) {
  if (result.error) {
    throw new WrapperError(
      `could not query the npm registry for ${PACKAGE_NAME}@${version}: npm view could not be started`,
    );
  }
  if (result.status === 0) {
    const raw = String(result.stdout ?? '').trim();
    let parsed;
    try {
      parsed = JSON.parse(raw);
    } catch {
      throw new WrapperError(
        `npm registry returned an unparseable version for ${PACKAGE_NAME}@${version}`,
      );
    }
    if (parsed === version) {
      return { exists: true };
    }
    throw new WrapperError(
      `npm registry parity check failed: ${PACKAGE_NAME}@${version} reported an unexpected version`,
    );
  }
  const combined = sanitizeOutput(
    `${result.stderr ?? ''}\n${result.stdout ?? ''}`,
    secrets,
  );
  if (/E404|404 Not Found|is not in this registry|No matching version found|NOT_FOUND/i.test(combined)) {
    return { exists: false };
  }
  throw new WrapperError(
    `could not determine whether ${PACKAGE_NAME}@${version} already exists on npm` +
      `${combined.trim() ? `: ${combined.trim()}` : ''}`,
  );
}

export async function run({
  tag,
  checkOnly = false,
  env = process.env,
  packageDir = NPM_DIR,
  tempRoot = os.tmpdir(),
  runNpm = defaultRunNpm,
  log = (message) => console.log(message),
  nodeVersion = process.versions.node,
  registry = DEFAULT_REGISTRY,
} = {}) {
  const version = distributionVersionFromTag(tag);
  const token =
    typeof env[TOKEN_ENV] === 'string' && env[TOKEN_ENV].trim().length > 0 ? env[TOKEN_ENV] : '';
  const trusted = String(env[TRUSTED_VAR] ?? '').toLowerCase() === 'true';
  const secrets = [token];
  const isPrerelease = version.includes('-');
  const distTag = isPrerelease ? 'next' : 'latest';

  let authMode;
  if (checkOnly) {
    authMode = 'check';
  } else if (trusted) {
    authMode = 'oidc';
  } else if (token.length > 0) {
    authMode = 'token';
  } else {
    authMode = 'skip';
  }

  if (authMode === 'skip') {
    log(
      `NPM PUBLISH SKIPPED: ${TOKEN_ENV} is not configured and ${TRUSTED_VAR} is not 'true'; ` +
        `${PACKAGE_NAME}@${version} was not published.`,
    );
    return 0;
  }

  if (authMode === 'oidc') {
    if (!atLeast(parseVersionParts(nodeVersion), MIN_NODE)) {
      throw new WrapperError(
        `trusted publishing requires Node >= ${MIN_NODE.major}.${MIN_NODE.minor}.${MIN_NODE.patch}`,
      );
    }
    const npmVersionResult = runNpm(['--version'], {
      cwd: packageDir,
      env: childEnv(env),
    });
    if (npmVersionResult.error || npmVersionResult.status !== 0) {
      throw commandFailure('checking npm CLI version for trusted publishing', npmVersionResult, secrets);
    }
    const npmVersion = String(npmVersionResult.stdout ?? '').trim();
    if (!atLeast(parseVersionParts(npmVersion), MIN_NPM)) {
      throw new WrapperError(
        `trusted publishing requires npm CLI >= ${MIN_NPM.major}.${MIN_NPM.minor}.${MIN_NPM.patch} ` +
          `(found ${safeToken(npmVersion)})`,
      );
    }
  }

  if (authMode !== 'check') {
    const viewResult = runNpm(
      [
        'view',
        `${PACKAGE_NAME}@${version}`,
        'version',
        '--json',
        '--registry',
        registry,
      ],
      { cwd: packageDir, env: childEnv(env) },
    );
    const existing = interpretExistingVersion(viewResult, version, secrets);
    if (existing.exists) {
      log(
        `npm publish parity verified: ${PACKAGE_NAME}@${version} is already published at the ` +
          'expected version; skipping publish (versions are never overwritten).',
      );
      return 0;
    }
  }

  const stage = await stagePackage({ packageDir, version, tempRoot });
  const cleanup = [stage.stageDir];
  try {
    await verifyPackedContents({
      stageDir: stage.stageDir,
      version,
      expectedFiles: stage.expectedFiles,
      runNpm,
      env: childEnv(env),
      secrets,
    });

    if (authMode === 'check') {
      log(
        `npm publish check passed: staged ${PACKAGE_NAME}@${version} ` +
          `(${stage.expectedFiles.length} files including README.md and LICENSE); nothing was published.`,
      );
      return 0;
    }

    const publishArgs = [
      'publish',
      '--access',
      'public',
      '--tag',
      distTag,
      '--registry',
      registry,
    ];
    let publishEnv = childEnv(env);
    if (authMode === 'token') {
      const configDir = await fsp.mkdtemp(path.join(tempRoot, 'promptpacket-npm-config-'));
      cleanup.push(configDir);
      const registryHost = new URL(registry).host;
      const userConfigPath = path.join(configDir, '.npmrc');
      await fsp.writeFile(
        userConfigPath,
        `registry=${registry}\n//${registryHost}/:_authToken=\${NODE_AUTH_TOKEN}\n`,
        { encoding: 'utf8', mode: 0o600 },
      );
      publishArgs.push('--userconfig', userConfigPath);
      publishEnv = childEnv(env, { NODE_AUTH_TOKEN: token });
    } else if (authMode === 'oidc') {
      publishArgs.push('--provenance');
    }

    const publishResult = runNpm(publishArgs, {
      cwd: stage.stageDir,
      env: publishEnv,
    });
    if (publishResult.error || publishResult.status !== 0) {
      throw commandFailure(`npm publish for ${PACKAGE_NAME}@${version}`, publishResult, secrets);
    }
    log(
      `Published ${PACKAGE_NAME}@${version} (dist-tag ${distTag}, auth ` +
        `${authMode === 'token' ? TOKEN_ENV : 'trusted publishing'}).`,
    );
    return 0;
  } finally {
    for (const target of cleanup) {
      await fsp.rm(target, { recursive: true, force: true });
    }
  }
}

export function parseArgs(argv) {
  let tag = null;
  let checkOnly = false;
  for (let index = 0; index < argv.length; index += 1) {
    const arg = argv[index];
    if (arg === '--check-only') {
      checkOnly = true;
    } else if (arg === '--tag') {
      if (index + 1 >= argv.length) {
        throw new WrapperError('missing value for --tag');
      }
      tag = argv[index + 1];
      index += 1;
    } else if (arg.startsWith('--tag=')) {
      tag = arg.slice('--tag='.length);
    } else if (arg === '--help' || arg === '-h') {
      return { help: true };
    } else {
      throw new WrapperError('unknown argument (see --help)');
    }
  }
  if (tag === null || tag === '') {
    tag = typeof process.env.TAG === 'string' ? process.env.TAG : '';
  }
  if (!tag) {
    throw new WrapperError('missing release tag: pass --tag <vX.Y.Z> or set TAG');
  }
  return { tag, checkOnly, help: false };
}

export async function main(argv = []) {
  let options;
  try {
    options = parseArgs(argv);
  } catch (err) {
    const message = err instanceof WrapperError ? err.message : 'invalid arguments';
    process.stderr.write(`npm publish automation: ${message}\n`);
    return 2;
  }
  if (options.help) {
    process.stdout.write(USAGE);
    return 0;
  }
  try {
    return await run({ tag: options.tag, checkOnly: options.checkOnly });
  } catch (err) {
    const message =
      err instanceof WrapperError ? err.message : 'unexpected error (fail closed)';
    process.stderr.write(`npm publish automation: ${message}\n`);
    return 1;
  }
}

const isDirect = (() => {
  const entry = process.argv[1];
  if (!entry) {
    return false;
  }
  try {
    return import.meta.url === pathToFileURL(path.resolve(entry)).href;
  } catch {
    return false;
  }
})();

if (isDirect) {
  main(process.argv.slice(2)).then((code) => {
    process.exitCode = code;
  });
}
