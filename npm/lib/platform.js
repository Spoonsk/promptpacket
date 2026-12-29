// Platform mapping for the six released binaries
// (linux/darwin/windows x amd64/arm64). Anything else fails closed.
import { WrapperError } from './errors.js';

const GOOS_BY_PLATFORM = new Map([
  ['linux', 'linux'],
  ['darwin', 'darwin'],
  ['win32', 'windows'],
]);

const GOARCH_BY_ARCH = new Map([
  ['x64', 'amd64'],
  ['arm64', 'arm64'],
]);

export function resolveTarget(platform = process.platform, arch = process.arch) {
  const goos = GOOS_BY_PLATFORM.get(platform);
  if (!goos) {
    throw new WrapperError(`unsupported platform for promptpacket release binaries: ${safeToken(platform)}`);
  }
  const goarch = GOARCH_BY_ARCH.get(arch);
  if (!goarch) {
    throw new WrapperError(
      `unsupported architecture for promptpacket release binaries: ${safeToken(arch)} on ${goos}`,
    );
  }
  return { goos, goarch };
}

export function assetName(tag, target) {
  const suffix = target.goos === 'windows' ? '.exe' : '';
  return `promptpacket_${tag}_${target.goos}_${target.goarch}${suffix}`;
}

export function binaryFileName(target) {
  return target.goos === 'windows' ? 'promptpacket.exe' : 'promptpacket';
}

function safeToken(value) {
  if (typeof value !== 'string' || !/^[A-Za-z0-9_-]{1,32}$/.test(value)) {
    return 'unknown';
  }
  return value;
}
