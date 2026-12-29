import test from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { forward } from '../lib/forward.js';
import { WrapperError } from '../lib/errors.js';

function fakeChild() {
  const child = new EventEmitter();
  child.killCalls = [];
  child.kill = (signal) => {
    child.killCalls.push(signal);
    return true;
  };
  return child;
}

function fakeProc(platform = 'linux') {
  const proc = new EventEmitter();
  proc.platform = platform;
  return proc;
}

test('forward spawns the binary with inherited stdio and exact args', () => {
  const child = fakeChild();
  const proc = fakeProc();
  const captured = {};
  const promise = forward('/cache/promptpacket', ['init', '--dry-run', 'two words', ''], {
    spawnImpl: (binaryPath, args, options) => {
      captured.binaryPath = binaryPath;
      captured.args = args;
      captured.options = options;
      return child;
    },
    proc,
  });
  assert.equal(captured.binaryPath, '/cache/promptpacket');
  assert.deepEqual(captured.args, ['init', '--dry-run', 'two words', '']);
  assert.deepEqual(captured.options, { stdio: 'inherit' });
  child.emit('exit', 0, null);
  return promise.then((code) => {
    assert.equal(code, 0);
    assert.equal(proc.listenerCount('SIGINT'), 0);
    assert.equal(proc.listenerCount('SIGTERM'), 0);
  });
});

test('forward resolves the child exit code or signal-derived status', async () => {
  for (const [code, signal, expected] of [
    [42, null, 42],
    [0, null, 0],
    [null, 'SIGINT', 130],
    [null, 'SIGTERM', 143],
    [null, 'SIGHUP', 129],
    [null, 'SIGKILL', 137],
  ]) {
    const child = fakeChild();
    const proc = fakeProc();
    const promise = forward('bin', [], {
      spawnImpl: () => child,
      proc,
    });
    child.emit('exit', code, signal);
    assert.equal(await promise, expected, `exit(${code}, ${signal})`);
  }
});

test('forward forwards signals to the child and cleans up listeners', async () => {
  const child = fakeChild();
  const proc = fakeProc('linux');
  const promise = forward('bin', ['wait'], { spawnImpl: () => child, proc });
  assert.equal(proc.listenerCount('SIGINT'), 1);
  assert.equal(proc.listenerCount('SIGTERM'), 1);
  assert.equal(proc.listenerCount('SIGHUP'), 1);
  assert.equal(proc.listenerCount('SIGQUIT'), 1);
  proc.emit('SIGINT');
  assert.deepEqual(child.killCalls, ['SIGINT']);
  proc.emit('SIGTERM');
  assert.deepEqual(child.killCalls, ['SIGINT', 'SIGTERM']);
  child.emit('exit', 0, null);
  assert.equal(await promise, 0);
  for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP', 'SIGQUIT']) {
    assert.equal(proc.listenerCount(signal), 0, `${signal} listener must be removed`);
  }
});

test('forward registers the platform-appropriate signals on win32', async () => {
  const child = fakeChild();
  const proc = fakeProc('win32');
  const promise = forward('promptpacket.exe', [], { spawnImpl: () => child, proc });
  assert.equal(proc.listenerCount('SIGINT'), 1);
  assert.equal(proc.listenerCount('SIGTERM'), 1);
  assert.equal(proc.listenerCount('SIGHUP'), 0);
  assert.equal(proc.listenerCount('SIGQUIT'), 0);
  proc.emit('SIGINT');
  assert.deepEqual(child.killCalls, ['SIGINT']);
  child.emit('exit', 7, null);
  assert.equal(await promise, 7);
});

test('forward fails closed when spawning throws or emits an error', async () => {
  await assert.rejects(
    () =>
      forward('bin', [], {
        spawnImpl: () => {
          throw new Error('ENOENT');
        },
        proc: fakeProc(),
      }),
    (err) => err instanceof WrapperError && /failed to start/.test(err.message),
  );

  await assert.rejects(
    () =>
      forward('bin', [], {
        spawnImpl: () => null,
        proc: fakeProc(),
      }),
    WrapperError,
  );

  const child = fakeChild();
  const proc = fakeProc();
  const promise = forward('bin', [], { spawnImpl: () => child, proc });
  child.emit('error', new Error('spawn EACCES'));
  await assert.rejects(
    () => promise,
    (err) => err instanceof WrapperError && /failed to execute/.test(err.message),
  );
  assert.equal(proc.listenerCount('SIGINT'), 0);
});

test('a signal after exit does not call child.kill again', async () => {
  const child = fakeChild();
  const proc = fakeProc();
  const promise = forward('bin', [], { spawnImpl: () => child, proc });
  child.emit('exit', 0, null);
  assert.equal(await promise, 0);
  // Listeners are removed, so emitting does nothing.
  proc.emit('SIGINT');
  assert.deepEqual(child.killCalls, []);
});
