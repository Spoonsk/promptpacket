import test from 'node:test';
import assert from 'node:assert/strict';
import { assetName, binaryFileName, resolveTarget } from '../lib/platform.js';
import { WrapperError } from '../lib/errors.js';

test('platform and architecture map to the six released targets', () => {
  const matrix = [
    ['linux', 'x64', { goos: 'linux', goarch: 'amd64' }, 'promptpacket_v0.2.0_linux_amd64', 'promptpacket'],
    ['linux', 'arm64', { goos: 'linux', goarch: 'arm64' }, 'promptpacket_v0.2.0_linux_arm64', 'promptpacket'],
    ['darwin', 'x64', { goos: 'darwin', goarch: 'amd64' }, 'promptpacket_v0.2.0_darwin_amd64', 'promptpacket'],
    ['darwin', 'arm64', { goos: 'darwin', goarch: 'arm64' }, 'promptpacket_v0.2.0_darwin_arm64', 'promptpacket'],
    ['win32', 'x64', { goos: 'windows', goarch: 'amd64' }, 'promptpacket_v0.2.0_windows_amd64.exe', 'promptpacket.exe'],
    ['win32', 'arm64', { goos: 'windows', goarch: 'arm64' }, 'promptpacket_v0.2.0_windows_arm64.exe', 'promptpacket.exe'],
  ];
  for (const [platform, arch, target, asset, binary] of matrix) {
    const resolved = resolveTarget(platform, arch);
    assert.deepEqual(resolved, target);
    assert.equal(assetName('v0.2.0', resolved), asset);
    assert.equal(binaryFileName(resolved), binary);
  }
});

test('asset names keep prerelease tag identifiers', () => {
  const target = { goos: 'linux', goarch: 'amd64' };
  assert.equal(
    assetName('v0.2.0-rc.1', target),
    'promptpacket_v0.2.0-rc.1_linux_amd64',
  );
});

test('unsupported platform or architecture fails closed', () => {
  for (const platform of ['freebsd', 'sunos', 'aix', '', '../linux', 'linux;rm']) {
    assert.throws(
      () => resolveTarget(platform, 'x64'),
      (err) => err instanceof WrapperError && /unsupported platform/.test(err.message),
    );
  }
  for (const arch of ['ia32', 'ppc64', 's390x', '', 'x64;evil']) {
    assert.throws(
      () => resolveTarget('linux', arch),
      (err) => err instanceof WrapperError && /unsupported architecture/.test(err.message),
    );
  }
});
