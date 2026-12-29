import test from 'node:test';
import assert from 'node:assert/strict';
import {
  DEV_PACKAGE_VERSION,
  distributionVersionFromTag,
  expectedVersionLine,
  parseDistributionVersion,
  releaseAssetsBaseUrl,
  resolveReleaseVersion,
  tagFromDistributionVersion,
} from '../lib/version.js';
import { WrapperError } from '../lib/errors.js';

test('parseDistributionVersion accepts release distribution versions', () => {
  const valid = [
    ['0.2.0', false],
    ['1.2.3', false],
    ['0.2.0-rc.1', true],
    ['0.2.0-rc-1', true],
    ['0.2.0--rc.1', true],
    ['0.2.0-alpha.beta-2', true],
    ['0.0.0', false],
  ];
  for (const [version, isPrerelease] of valid) {
    const parsed = parseDistributionVersion(version);
    assert.equal(parsed.version, version);
    assert.equal(parsed.isPrerelease, isPrerelease);
  }
});

test('parseDistributionVersion rejects malformed versions', () => {
  const invalid = [
    '',
    '1',
    '1.2',
    'v0.2.0',
    '01.2.3',
    '0.02.3',
    '0.2.03',
    '0.2.0+build',
    '0.2.0-',
    '0.2.0-rc..1',
    '0.2.0-rc.',
    '0.2.0-.rc',
    '0.2.0-rc/1',
    '0.2.0-01',
    '0.2.0-rc.01',
    ' 0.2.0',
  ];
  for (const version of invalid) {
    assert.throws(
      () => parseDistributionVersion(version),
      (err) => err instanceof WrapperError,
      `expected ${JSON.stringify(version)} to be rejected`,
    );
  }
});

test('resolveReleaseVersion rejects the development placeholder and malformed versions', () => {
  assert.equal(resolveReleaseVersion('0.2.0'), '0.2.0');
  assert.throws(
    () => resolveReleaseVersion(DEV_PACKAGE_VERSION),
    /development placeholder/,
  );
  assert.throws(() => resolveReleaseVersion('0.2.0+build'), WrapperError);
  assert.throws(() => resolveReleaseVersion(''), WrapperError);
  assert.throws(() => resolveReleaseVersion(undefined), WrapperError);
});

test('tag and distribution version mapping is exact parity', () => {
  assert.equal(tagFromDistributionVersion('0.2.0'), 'v0.2.0');
  assert.equal(tagFromDistributionVersion('0.2.0-rc.1'), 'v0.2.0-rc.1');
  assert.equal(distributionVersionFromTag('v0.2.0'), '0.2.0');
  assert.equal(distributionVersionFromTag('v0.2.0-rc.1'), '0.2.0-rc.1');
  assert.equal(expectedVersionLine('0.2.0'), 'promptpacket v0.2.0');
  assert.equal(
    releaseAssetsBaseUrl('0.2.0'),
    'https://github.com/Spoonsk/promptpacket/releases/download/v0.2.0',
  );
  assert.throws(() => distributionVersionFromTag('0.2.0'), WrapperError);
  assert.throws(() => distributionVersionFromTag('v0.2.0+build'), WrapperError);
  assert.throws(() => distributionVersionFromTag('v01.2.3'), WrapperError);
  assert.throws(() => distributionVersionFromTag('main'), WrapperError);
  assert.throws(() => distributionVersionFromTag(''), WrapperError);
});
