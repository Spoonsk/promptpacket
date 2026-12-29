import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import fsp from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  DEFAULT_REGISTRY,
  parseArgs,
  run,
  sanitizeOutput,
} from '../scripts/publish.mjs';
import { WrapperError } from '../lib/errors.js';
import { DEV_PACKAGE_VERSION } from '../lib/version.js';

const NPM_DIR = path.resolve(fileURLToPath(new URL('..', import.meta.url)));
const REPO_ROOT = path.resolve(NPM_DIR, '..');
const SYNTHETIC_TOKEN = 'synthetic-npm-publish-token-not-a-real-secret';
const VERSION = '9.8.7';
const TAG = 'v9.8.7';

function listFilesRecursive(root) {
  const out = [];
  const walk = (dir, prefix) => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const rel = prefix ? `${prefix}/${entry.name}` : entry.name;
      if (entry.isDirectory()) {
        walk(path.join(dir, entry.name), rel);
      } else if (entry.isFile()) {
        out.push(rel);
      }
    }
  };
  walk(root, '');
  return out.sort();
}

function makeRunner(options = {}) {
  const calls = [];
  const runner = (args, opts) => {
    const call = { args: [...args], cwd: opts.cwd, env: opts.env };
    calls.push(call);
    if (args[0] === '--version') {
      return { status: 0, stdout: `${options.npmVersion ?? '11.5.1'}\n`, stderr: '' };
    }
    if (args[0] === 'view') {
      if (options.viewError) {
        return options.viewError;
      }
      if (options.existingVersion) {
        return {
          status: 0,
          stdout: `${JSON.stringify(options.existingVersion)}\n`,
          stderr: '',
        };
      }
      return {
        status: 1,
        stdout: '',
        stderr: `npm error code E404\nnpm error 404 '${args[1]}' is not in this registry.\n`,
      };
    }
    if (args[0] === 'pack') {
      const manifest = JSON.parse(fs.readFileSync(path.join(opts.cwd, 'package.json'), 'utf8'));
      const files = listFilesRecursive(opts.cwd).map((file) => ({ path: file }));
      call.stagedManifest = manifest;
      call.stagedFiles = files.map((file) => file.path);
      if (options.packError) {
        return options.packError;
      }
      return {
        status: 0,
        stdout: JSON.stringify([{ name: manifest.name, version: manifest.version, files }]),
        stderr: '',
      };
    }
    if (args[0] === 'publish') {
      call.userConfigPath = args.includes('--userconfig')
        ? args[args.indexOf('--userconfig') + 1]
        : null;
      call.userConfigContents =
        call.userConfigPath && fs.existsSync(call.userConfigPath)
          ? fs.readFileSync(call.userConfigPath, 'utf8')
          : null;
      call.userConfigMode =
        call.userConfigPath && fs.existsSync(call.userConfigPath)
          ? fs.statSync(call.userConfigPath).mode & 0o777
          : null;
      if (options.publishHandler) {
        return options.publishHandler(call);
      }
      return { status: 0, stdout: 'published\n', stderr: '' };
    }
    return { status: 1, stdout: '', stderr: 'unexpected npm command' };
  };
  return { runner, calls };
}

function makeLogs() {
  const logs = [];
  return { logs, log: (message) => logs.push(String(message)) };
}

async function makePackageFixture(dir, { manifest = {}, rootLicense = 'same' } = {}) {
  const packageDir = path.join(dir, 'npm');
  await fsp.mkdir(packageDir, { recursive: true });
  const baseManifest = {
    name: 'promptpacket',
    version: DEV_PACKAGE_VERSION,
    description: 'fixture',
    license: 'MIT',
    type: 'module',
    bin: { promptpacket: 'bin/promptpacket.js' },
    files: ['bin/', 'lib/', 'README.md', 'LICENSE'],
    ...manifest,
  };
  await fsp.writeFile(
    path.join(packageDir, 'package.json'),
    `${JSON.stringify(baseManifest, null, 2)}\n`,
  );
  await fsp.copyFile(path.join(NPM_DIR, 'README.md'), path.join(packageDir, 'README.md'));
  await fsp.copyFile(path.join(NPM_DIR, 'LICENSE'), path.join(packageDir, 'LICENSE'));
  await fsp.cp(path.join(NPM_DIR, 'bin'), path.join(packageDir, 'bin'), { recursive: true });
  await fsp.cp(path.join(NPM_DIR, 'lib'), path.join(packageDir, 'lib'), { recursive: true });
  await fsp.writeFile(
    path.join(dir, 'LICENSE'),
    rootLicense === 'same' ? await fsp.readFile(path.join(NPM_DIR, 'LICENSE')) : 'other license\n',
  );
  return packageDir;
}

test('parseArgs handles tag, check-only, help and unknown/missing arguments', () => {
  assert.deepEqual(parseArgs(['--tag', 'v0.2.0']), { tag: 'v0.2.0', checkOnly: false, help: false });
  assert.deepEqual(parseArgs(['--tag=v0.2.0', '--check-only']), {
    tag: 'v0.2.0',
    checkOnly: true,
    help: false,
  });
  assert.deepEqual(parseArgs(['--help']), { help: true });
  assert.throws(() => parseArgs(['--tag']), /missing value/);
  assert.throws(() => parseArgs(['--secret', SYNTHETIC_TOKEN]), (err) => {
    assert.ok(err instanceof WrapperError);
    assert.match(err.message, /unknown argument/);
    assert.ok(!err.message.includes(SYNTHETIC_TOKEN));
    return true;
  });
  assert.throws(
    () => {
      const previous = process.env.TAG;
      process.env.TAG = '';
      try {
        parseArgs([]);
      } finally {
        if (previous === undefined) {
          delete process.env.TAG;
        } else {
          process.env.TAG = previous;
        }
      }
    },
    /missing release tag/,
  );
});

test('run skips cleanly and loudly without credentials', async () => {
  const { runner, calls } = makeRunner();
  const { logs, log } = makeLogs();
  const code = await run({ tag: TAG, env: {}, runNpm: runner, log });
  assert.equal(code, 0);
  assert.equal(calls.length, 0, 'skip must not contact npm or stage');
  assert.match(logs.join('\n'), /NPM PUBLISH SKIPPED/);
  assert.match(logs.join('\n'), /NPM_TOKEN/);
  assert.match(logs.join('\n'), /NPM_TRUSTED_PUBLISHING/);
  assert.match(logs.join('\n'), new RegExp(`promptpacket@${VERSION}`));
});

test('run rejects a malformed release tag before any npm command', async () => {
  const { runner, calls } = makeRunner();
  const { log } = makeLogs();
  for (const tag of ['0.2.0', 'v0.2.0+build', 'v01.2.3', 'main', '']) {
    await assert.rejects(
      () => run({ tag, env: { NPM_TOKEN: SYNTHETIC_TOKEN }, runNpm: runner, log }),
      WrapperError,
    );
  }
  assert.equal(calls.length, 0);
});

test('token mode stamps the version, verifies packed LICENSE/README and publishes without exposing the token', async () => {
  const { runner, calls } = makeRunner();
  const { logs, log } = makeLogs();
  const code = await run({
    tag: TAG,
    env: { NPM_TOKEN: SYNTHETIC_TOKEN },
    runNpm: runner,
    log,
  });
  assert.equal(code, 0);
  assert.deepEqual(
    calls.map((call) => call.args[0]),
    ['view', 'pack', 'publish'],
  );

  const view = calls[0];
  assert.deepEqual(
    view.args.slice(0, 2),
    ['view', `promptpacket@${VERSION}`],
  );
  assert.ok(view.args.includes(DEFAULT_REGISTRY));
  assert.equal(view.env.NPM_TOKEN, undefined);
  assert.equal(view.env.NODE_AUTH_TOKEN, undefined);

  const pack = calls[1];
  assert.equal(pack.stagedManifest.version, VERSION);
  assert.equal(pack.stagedManifest.name, 'promptpacket');
  assert.ok(pack.stagedFiles.includes('README.md'));
  assert.ok(pack.stagedFiles.includes('LICENSE'));
  assert.ok(pack.stagedFiles.includes('bin/promptpacket.js'));
  assert.ok(pack.stagedFiles.some((file) => file.startsWith('lib/')));
  assert.ok(
    pack.stagedFiles.every(
      (file) =>
        file === 'package.json' ||
        file === 'README.md' ||
        file === 'LICENSE' ||
        file.startsWith('bin/') ||
        file.startsWith('lib/'),
    ),
    'tests and scripts must not be staged into the published package',
  );
  assert.equal(pack.env.NODE_AUTH_TOKEN, undefined);

  const publish = calls[2];
  assert.ok(publish.args.includes('publish'));
  assert.ok(publish.args.includes('--access'));
  assert.ok(publish.args.includes('public'));
  assert.ok(publish.args.includes('--tag'));
  assert.equal(publish.args[publish.args.indexOf('--tag') + 1], 'latest');
  assert.ok(publish.args.includes('--registry'));
  assert.equal(publish.args[publish.args.indexOf('--registry') + 1], DEFAULT_REGISTRY);
  assert.ok(publish.args.includes('--userconfig'));
  assert.equal(publish.env.NODE_AUTH_TOKEN, SYNTHETIC_TOKEN);
  assert.equal(publish.env.NPM_TOKEN, undefined);
  assert.ok(publish.userConfigContents.includes('${NODE_AUTH_TOKEN}'));
  assert.ok(!publish.userConfigContents.includes(SYNTHETIC_TOKEN), 'token must stay in env only');
  if (process.platform !== 'win32') {
    assert.equal(publish.userConfigMode, 0o600);
  }

  const allLogs = logs.join('\n');
  assert.match(allLogs, new RegExp(`Published promptpacket@${VERSION}`));
  assert.ok(!allLogs.includes(SYNTHETIC_TOKEN), 'token must never be printed');
});

test('prerelease tags publish under the next dist-tag', async () => {
  const { runner, calls } = makeRunner();
  const { log } = makeLogs();
  const code = await run({
    tag: 'v0.2.0-rc.1',
    env: { NPM_TOKEN: SYNTHETIC_TOKEN },
    runNpm: runner,
    log,
  });
  assert.equal(code, 0);
  const publish = calls.find((call) => call.args[0] === 'publish');
  assert.equal(publish.args[publish.args.indexOf('--tag') + 1], 'next');
  assert.equal(calls.find((call) => call.args[0] === 'pack').stagedManifest.version, '0.2.0-rc.1');
});

test('publish failures sanitize the token out of output and errors', async () => {
  const { runner, calls } = makeRunner({
    publishHandler: () => ({
      status: 1,
      stdout: `debug output token=${SYNTHETIC_TOKEN}\n`,
      stderr: `npm error 401 unauthorized with ${SYNTHETIC_TOKEN}\n`,
    }),
  });
  const { log } = makeLogs();
  await assert.rejects(
    () =>
      run({
        tag: TAG,
        env: { NPM_TOKEN: SYNTHETIC_TOKEN },
        runNpm: runner,
        log,
      }),
    (err) => {
      assert.ok(err instanceof WrapperError);
      assert.match(err.message, /npm publish for promptpacket@9\.8\.7 failed/);
      assert.ok(!err.message.includes(SYNTHETIC_TOKEN));
      assert.match(err.message, /\[REDACTED:token\]/);
      return true;
    },
  );
  assert.equal(calls.at(-1).args[0], 'publish');
  assert.equal(
    sanitizeOutput(`token ${SYNTHETIC_TOKEN}`, [SYNTHETIC_TOKEN]),
    'token [REDACTED:token]',
  );
});

test('an existing published version is parity-verified and never overwritten', async () => {
  const { runner, calls } = makeRunner({ existingVersion: VERSION });
  const { logs, log } = makeLogs();
  const code = await run({
    tag: TAG,
    env: { NPM_TOKEN: SYNTHETIC_TOKEN },
    runNpm: runner,
    log,
  });
  assert.equal(code, 0);
  assert.deepEqual(calls.map((call) => call.args[0]), ['view']);
  assert.match(logs.join('\n'), /already published/);
  assert.match(logs.join('\n'), /parity verified/);
  assert.ok(!logs.join('\n').includes(SYNTHETIC_TOKEN));
});

test('existing version mismatch or registry failure fails closed without publishing', async () => {
  {
    const { runner, calls } = makeRunner({ existingVersion: '1.2.3' });
    const { log } = makeLogs();
    await assert.rejects(
      () => run({ tag: TAG, env: { NPM_TOKEN: SYNTHETIC_TOKEN }, runNpm: runner, log }),
      /parity check failed/,
    );
    assert.deepEqual(calls.map((call) => call.args[0]), ['view']);
  }
  {
    const { runner, calls } = makeRunner({
      viewError: { status: 1, stdout: '', stderr: 'npm error ECONNRESET network down\n' },
    });
    const { log } = makeLogs();
    await assert.rejects(
      () => run({ tag: TAG, env: { NPM_TOKEN: SYNTHETIC_TOKEN }, runNpm: runner, log }),
      /could not determine whether promptpacket@9\.8\.7 already exists/,
    );
    assert.deepEqual(calls.map((call) => call.args[0]), ['view']);
  }
});

test('trusted publishing (OIDC) mode uses provenance, no token and checks Node/npm minimums', async () => {
  const { runner, calls } = makeRunner({ npmVersion: '11.5.1' });
  const { logs, log } = makeLogs();
  const code = await run({
    tag: TAG,
    env: { NPM_TRUSTED_PUBLISHING: 'true', NPM_TOKEN: SYNTHETIC_TOKEN },
    nodeVersion: '22.14.0',
    runNpm: runner,
    log,
  });
  assert.equal(code, 0);
  assert.deepEqual(
    calls.map((call) => call.args[0]),
    ['--version', 'view', 'pack', 'publish'],
  );
  for (const call of calls) {
    assert.equal(call.env.NODE_AUTH_TOKEN, undefined);
    assert.equal(call.env.NPM_TOKEN, undefined);
  }
  const publish = calls.at(-1);
  assert.ok(publish.args.includes('--provenance'));
  assert.ok(!publish.args.includes('--userconfig'));
  assert.equal(publish.userConfigPath, null);
  assert.match(logs.join('\n'), /trusted publishing/);
  assert.ok(!logs.join('\n').includes(SYNTHETIC_TOKEN));

  {
    const tooOldNode = makeRunner();
    const { log: logNode } = makeLogs();
    await assert.rejects(
      () =>
        run({
          tag: TAG,
          env: { NPM_TRUSTED_PUBLISHING: 'true' },
          nodeVersion: '22.13.9',
          runNpm: tooOldNode.runner,
          log: logNode,
        }),
      /trusted publishing requires Node >= 22\.14\.0/,
    );
    assert.equal(tooOldNode.calls.length, 0);
  }
  {
    const tooOldNpm = makeRunner({ npmVersion: '11.4.0' });
    const { log: logNpm } = makeLogs();
    await assert.rejects(
      () =>
        run({
          tag: TAG,
          env: { NPM_TRUSTED_PUBLISHING: 'true' },
          nodeVersion: '22.14.0',
          runNpm: tooOldNpm.runner,
          log: logNpm,
        }),
      /trusted publishing requires npm CLI >= 11\.5\.1/,
    );
    assert.deepEqual(tooOldNpm.calls.map((call) => call.args[0]), ['--version']);
  }
});

test('check-only stages and verifies package contents without registry or credentials', async () => {
  const { runner, calls } = makeRunner();
  const { logs, log } = makeLogs();
  const code = await run({ tag: TAG, checkOnly: true, env: {}, runNpm: runner, log });
  assert.equal(code, 0);
  assert.deepEqual(calls.map((call) => call.args[0]), ['pack']);
  assert.equal(calls[0].stagedManifest.version, VERSION);
  assert.match(logs.join('\n'), /npm publish check passed/);
  assert.match(logs.join('\n'), /nothing was published/);
});

test('staging guards manifest identity, parity, private flag and LICENSE drift', async () => {
  const cases = [
    {
      label: 'source version mismatch',
      manifest: { version: '1.2.3' },
      pattern: /must be 0\.0\.0-dev or match 9\.8\.7/,
    },
    { label: 'wrong package name', manifest: { name: 'other-package' }, pattern: /name must be promptpacket/ },
    {
      label: 'wrong bin mapping',
      manifest: { bin: { promptpacket: 'bin/other.js' } },
      pattern: /bin\.promptpacket/,
    },
    { label: 'non-MIT license', manifest: { license: 'Apache-2.0' }, pattern: /license must be MIT/ },
    { label: 'private package', manifest: { private: true }, pattern: /must not be private/ },
  ];
  for (const testCase of cases) {
    const dir = await fsp.mkdtemp(path.join(os.tmpdir(), 'promptpacket-publish-guard-'));
    try {
      const packageDir = await makePackageFixture(dir, { manifest: testCase.manifest });
      const { runner, calls } = makeRunner();
      const { log } = makeLogs();
      await assert.rejects(
        () =>
          run({
            tag: TAG,
            env: { NPM_TOKEN: SYNTHETIC_TOKEN },
            packageDir,
            runNpm: runner,
            log,
          }),
        (err) => err instanceof WrapperError && testCase.pattern.test(err.message),
        testCase.label,
      );
      assert.ok(!calls.some((call) => call.args[0] === 'publish'), testCase.label);
    } finally {
      await fsp.rm(dir, { recursive: true, force: true });
    }
  }

  const dir = await fsp.mkdtemp(path.join(os.tmpdir(), 'promptpacket-publish-license-'));
  try {
    const packageDir = await makePackageFixture(dir, { rootLicense: 'different' });
    const { runner, calls } = makeRunner();
    const { log } = makeLogs();
    await assert.rejects(
      () =>
        run({
          tag: TAG,
          env: { NPM_TOKEN: SYNTHETIC_TOKEN },
          packageDir,
          runNpm: runner,
          log,
        }),
      /npm\/LICENSE does not match the repository LICENSE/,
    );
    assert.ok(!calls.some((call) => call.args[0] === 'publish'));
  } finally {
    await fsp.rm(dir, { recursive: true, force: true });
  }
});

test('real check-only run stages and verifies the real package with npm pack --dry-run', async () => {
  const { logs, log } = makeLogs();
  // Preserve PATH/runtime env so npm can start on every runner, but strip
  // npm credentials: check-only must need no credentials (childEnv strips token
  // env defensively regardless).
  const env = { ...process.env };
  delete env.NPM_TOKEN;
  delete env.NPM_TRUSTED_PUBLISHING;
  delete env.NODE_AUTH_TOKEN;
  const code = await run({ tag: 'v0.2.0', checkOnly: true, env, log });
  assert.equal(code, 0);
  const output = logs.join('\n');
  assert.match(output, /npm publish check passed: staged promptpacket@0\.2\.0/);
  assert.match(output, /including README\.md and LICENSE/);
});
