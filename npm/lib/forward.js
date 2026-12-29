// Execute the verified release binary with inherited stdio (stdin/stdout/stderr
// pass straight through), forwarding argv unchanged, terminal signals to the
// child, and the child's exit code/signal status back to the caller.
import { spawn } from 'node:child_process';
import os from 'node:os';
import { WrapperError } from './errors.js';

const SIGNAL_NUMBERS = os.constants && os.constants.signals ? os.constants.signals : {};

function signalExitCode(signal) {
  const number = SIGNAL_NUMBERS[signal];
  return typeof number === 'number' ? 128 + number : 1;
}

export function forward(binaryPath, args, { spawnImpl = spawn, proc = process } = {}) {
  return new Promise((resolve, reject) => {
    let child;
    try {
      child = spawnImpl(binaryPath, args, { stdio: 'inherit' });
    } catch {
      reject(new WrapperError('failed to start the promptpacket release binary'));
      return;
    }
    if (!child || typeof child.once !== 'function') {
      reject(new WrapperError('failed to start the promptpacket release binary'));
      return;
    }

    let settled = false;
    const signalHandlers = new Map();

    const cleanup = () => {
      for (const [signal, handler] of signalHandlers) {
        proc.removeListener(signal, handler);
      }
      signalHandlers.clear();
    };

    const finish = (code, signal) => {
      if (settled) {
        return;
      }
      settled = true;
      cleanup();
      if (typeof code === 'number') {
        resolve(code);
      } else if (typeof signal === 'string' && signal.length > 0) {
        resolve(signalExitCode(signal));
      } else {
        resolve(1);
      }
    };

    child.once('error', () => {
      if (settled) {
        return;
      }
      settled = true;
      cleanup();
      reject(new WrapperError('failed to execute the promptpacket release binary'));
    });

    child.once('exit', (code, signal) => finish(code, signal));

    const forwardedSignals =
      proc.platform === 'win32'
        ? ['SIGINT', 'SIGTERM']
        : ['SIGINT', 'SIGTERM', 'SIGHUP', 'SIGQUIT'];
    for (const signal of forwardedSignals) {
      const handler = () => {
        if (settled) {
          return;
        }
        try {
          child.kill(signal);
        } catch {
          /* ignore: the child may already have exited */
        }
      };
      signalHandlers.set(signal, handler);
      proc.on(signal, handler);
    }
  });
}
