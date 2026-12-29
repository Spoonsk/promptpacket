import test from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import fsp from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { resolveTarget } from '../lib/platform.js';
import { cachePaths } from '../lib/cache.js';
import { sha256FileHex } from '../lib/checksum.js';

const NPM_DIR = path.resolve(fileURLToPath(new URL('..', import.meta.url)));
const VERSION = '9.8.7';

const FAKE_MAIN_GO = `package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"
)

func main() {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		version := os.Getenv("FAKE_PROMPTPACKET_VERSION")
		if version == "" {
			version = "9.8.7"
		}
		fmt.Printf("promptpacket v%s\\n", version)
		return
	}
	if len(args) == 1 && args[0] == "--help" {
		fmt.Println("fake promptpacket help")
		return
	}
	if len(args) == 0 {
		fmt.Println("noargs")
		return
	}
	switch args[0] {
	case "args":
		fmt.Printf("args=%s\\n", strings.Join(args[1:], "|"))
	case "echo-stdin":
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			fmt.Fprintln(os.Stderr, "copy failed")
			os.Exit(5)
		}
	case "stderr-exit":
		fmt.Fprintln(os.Stderr, "fake-stderr-line")
		code := 0
		if len(args) > 1 {
			fmt.Sscanf(args[1], "%d", &code)
		}
		os.Exit(code)
	case "wait-signal":
		fmt.Println("READY")
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt)
		select {
		case sig := <-ch:
			fmt.Printf("signal=%v\\n", sig)
			os.Exit(0)
		case <-time.After(20 * time.Second):
			fmt.Println("TIMEOUT")
			os.Exit(3)
		}
	default:
		fmt.Printf("args=%s\\n", strings.Join(args, "|"))
	}
}
`;

const tempDirs = [];
const workspaces = [];
let fakeBinaryPath = null;
let goSkip = null;

test.before(async () => {
  const fixtureDir = await fsp.mkdtemp(path.join(os.tmpdir(), 'promptpacket-fakebin-'));
  tempDirs.push(fixtureDir);
  await fsp.writeFile(path.join(fixtureDir, 'go.mod'), 'module promptpacketfakenbin\n\ngo 1.22\n');
  await fsp.writeFile(path.join(fixtureDir, 'main.go'), FAKE_MAIN_GO);
  const outName = process.platform === 'win32' ? 'fake-promptpacket.exe' : 'fake-promptpacket';
  fakeBinaryPath = path.join(fixtureDir, outName);
  const result = spawnSync('go', ['build', '-buildvcs=false', '-trimpath', '-o', fakeBinaryPath, '.'], {
    cwd: fixtureDir,
    encoding: 'utf8',
    timeout: 120_000,
  });
  if (result.error && result.error.code === 'ENOENT') {
    goSkip = 'go toolchain not found; forwarding e2e covered by unit tests in CI-free environments';
    fakeBinaryPath = null;
    return;
  }
  if (result.status !== 0) {
    throw new Error(`failed to build synthetic fake binary: ${result.stderr || result.stdout}`);
  }
});

test.after(async () => {
  for (const dir of workspaces) {
    await fsp.rm(dir, { recursive: true, force: true });
  }
  for (const dir of tempDirs) {
    await fsp.rm(dir, { recursive: true, force: true });
  }
});

async function createWorkspace({
  version = VERSION,
  packageVersion = version,
  populateCache = true,
  fakeEnv = {},
} = {}) {
  // Include a space in the temp path so executable paths with spaces are
  // exercised on both Ubuntu and Windows.
  const root = await fsp.mkdtemp(path.join(os.tmpdir(), 'promptpacket e2e '));
  workspaces.push(root);
  const wrapperDir = path.join(root, 'wrapper');
  await fsp.mkdir(wrapperDir, { recursive: true });
  await fsp.cp(path.join(NPM_DIR, 'bin'), path.join(wrapperDir, 'bin'), { recursive: true });
  await fsp.cp(path.join(NPM_DIR, 'lib'), path.join(wrapperDir, 'lib'), { recursive: true });
  await fsp.writeFile(
    path.join(wrapperDir, 'package.json'),
    `${JSON.stringify(
      {
        name: 'promptpacket',
        version: packageVersion,
        type: 'module',
        bin: { promptpacket: 'bin/promptpacket.js' },
      },
      null,
      2,
    )}\n`,
  );
  const cacheDir = path.join(root, 'cache');
  if (populateCache && packageVersion !== '0.0.0-dev') {
    const target = resolveTarget();
    const paths = cachePaths(cacheDir, `v${version}`, target);
    await fsp.mkdir(paths.dir, { recursive: true });
    await fsp.copyFile(fakeBinaryPath, paths.binaryPath);
    if (process.platform !== 'win32') {
      await fsp.chmod(paths.binaryPath, 0o755);
    }
    const hash = await sha256FileHex(paths.binaryPath);
    await fsp.writeFile(paths.checksumPath, `${hash}\n`);
  }
  return {
    root,
    cacheDir,
    binPath: path.join(wrapperDir, 'bin', 'promptpacket.js'),
    env: {
      ...process.env,
      PROMPTPACKET_BIN_CACHE_DIR: cacheDir,
      ...fakeEnv,
    },
  };
}

function runWrapper(workspace, args, { input, killOnReady = false } = {}) {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [workspace.binPath, ...args], {
      env: workspace.env,
      stdio: ['pipe', 'pipe', 'pipe'],
    });
    let stdout = '';
    let stderr = '';
    let killed = false;
    const timer = setTimeout(() => {
      child.kill('SIGKILL');
      reject(new Error('wrapper e2e timeout'));
    }, 20_000);
    child.stdout.on('data', (chunk) => {
      stdout += chunk.toString('utf8');
      if (killOnReady && !killed && stdout.includes('READY')) {
        killed = true;
        child.kill('SIGINT');
      }
    });
    child.stderr.on('data', (chunk) => {
      stderr += chunk.toString('utf8');
    });
    child.on('error', (err) => {
      clearTimeout(timer);
      reject(err);
    });
    child.on('close', (code, signal) => {
      clearTimeout(timer);
      resolve({ code, signal, stdout, stderr });
    });
    if (input !== undefined) {
      child.stdin.end(input);
    } else {
      child.stdin.end();
    }
  });
}

test('wrapper --version reports the matching release binary version', async (t) => {
  if (goSkip) {
    return t.skip(goSkip);
  }
  const ws = await createWorkspace();
  const result = await runWrapper(ws, ['--version']);
  assert.equal(result.code, 0, result.stderr);
  assert.equal(result.stdout, `promptpacket v${VERSION}\n`);
  assert.equal(result.stderr, '');
});

test('wrapper forwards argv unchanged, including flags, spaces and empty args', async (t) => {
  if (goSkip) {
    return t.skip(goSkip);
  }
  const ws = await createWorkspace();
  const result = await runWrapper(ws, ['args', 'one', '--flag', 'two words', '']);
  assert.equal(result.code, 0, result.stderr);
  assert.equal(result.stdout, 'args=one|--flag|two words|\n');
  assert.equal(result.stderr, '');
});

test('wrapper forwards stdin and stdout byte-for-byte', async (t) => {
  if (goSkip) {
    return t.skip(goSkip);
  }
  const ws = await createWorkspace();
  const input = 'line1\nline2 with spaces & symbols\n';
  const result = await runWrapper(ws, ['echo-stdin'], { input });
  assert.equal(result.code, 0, result.stderr);
  assert.equal(result.stdout, input);
  assert.equal(result.stderr, '');
});

test('wrapper forwards stderr and the child exit code', async (t) => {
  if (goSkip) {
    return t.skip(goSkip);
  }
  const ws = await createWorkspace();
  const result = await runWrapper(ws, ['stderr-exit', '42']);
  assert.equal(result.code, 42);
  assert.equal(result.stdout, '');
  assert.equal(result.stderr, 'fake-stderr-line\n');
});

test('wrapper fails closed and removes the cache on binary version mismatch', async (t) => {
  if (goSkip) {
    return t.skip(goSkip);
  }
  const ws = await createWorkspace({ fakeEnv: { FAKE_PROMPTPACKET_VERSION: '1.0.0' } });
  const result = await runWrapper(ws, ['args', 'must-not-run']);
  assert.equal(result.code, 1);
  assert.equal(result.stdout, '');
  assert.match(result.stderr, /version mismatch/);
  assert.match(result.stderr, new RegExp(`expected promptpacket v${VERSION}`));
  assert.ok(!result.stderr.includes('must-not-run'));
});

test('wrapper rejects the unpublished development placeholder version without downloading', async (t) => {
  if (goSkip) {
    return t.skip(goSkip);
  }
  const ws = await createWorkspace({ packageVersion: '0.0.0-dev', populateCache: false });
  const result = await runWrapper(ws, ['--version']);
  assert.equal(result.code, 1);
  assert.equal(result.stdout, '');
  assert.match(result.stderr, /development placeholder/);
});

test(
  'wrapper forwards SIGINT to the child and returns its exit code',
  { skip: process.platform === 'win32' ? 'POSIX signal semantics; unit tests cover win32 listeners' : false },
  async (t) => {
    if (goSkip) {
      return t.skip(goSkip);
    }
    const ws = await createWorkspace();
    const result = await runWrapper(ws, ['wait-signal'], { killOnReady: true });
    assert.equal(result.code, 0, result.stderr);
    assert.match(result.stdout, /READY/);
    assert.match(result.stdout, /signal=interrupt/);
  },
);
