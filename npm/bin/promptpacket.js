#!/usr/bin/env node
import { main } from '../lib/main.js';
import { WrapperError } from '../lib/errors.js';

try {
  const code = await main(process.argv.slice(2));
  process.exitCode = typeof code === 'number' ? code : 1;
} catch (err) {
  const message =
    err instanceof WrapperError ? err.message : 'unexpected wrapper error (fail closed)';
  process.stderr.write(`promptpacket npm wrapper: ${message}\n`);
  process.exitCode = 1;
}
