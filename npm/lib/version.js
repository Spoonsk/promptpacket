// Version/tag identity helpers shared with the npm publish automation.
//
// The release tag is the single source of truth (ADR 0009): release tags are
// `vMAJOR.MINOR.PATCH[-PRERELEASE]` and the npm package/distribution version is
// the tag without its leading `v`. The Go guardrails in internal/version are
// the authoritative release-tag validator; these helpers mirror the mapping
// for the wrapper and the publish script and validate the distribution version
// defensively so malformed package versions fail closed.
import { WrapperError } from './errors.js';

export const PACKAGE_NAME = 'promptpacket';
export const REPO_OWNER = 'Spoonsk';
export const REPO_NAME = 'promptpacket';
export const GITHUB_REPO = `${REPO_OWNER}/${REPO_NAME}`;

// Placeholder version in the checked-in npm/package.json. The publish workflow
// stamps the exact distribution version (tag minus leading `v`) at publish
// time; there is no version-bump commit (ADR 0009).
export const DEV_PACKAGE_VERSION = '0.0.0-dev';

const NUMERIC_CORE = '(?:0|[1-9][0-9]*)';
const PRERELEASE_ID = '[0-9A-Za-z-]+';
const DISTRIBUTION_VERSION_RE = new RegExp(
  `^(${NUMERIC_CORE})\\.(${NUMERIC_CORE})\\.(${NUMERIC_CORE})(?:-(${PRERELEASE_ID}(?:\\.${PRERELEASE_ID})*))?$`,
);

// Validate a strict distribution version (tag minus leading "v"). Rejects
// leading zeros, empty identifiers and "+" build metadata to match the shared
// Go guardrail in internal/version.
export function parseDistributionVersion(version) {
  if (typeof version !== 'string' || version.length === 0) {
    throw new WrapperError('invalid distribution version: must be a non-empty MAJOR.MINOR.PATCH[-PRERELEASE] string');
  }
  if (version.includes('+')) {
    throw new WrapperError('invalid distribution version: build metadata (+...) is not supported');
  }
  const match = DISTRIBUTION_VERSION_RE.exec(version);
  if (!match) {
    throw new WrapperError('invalid distribution version: must be MAJOR.MINOR.PATCH[-PRERELEASE] with no leading zeros');
  }
  const prerelease = match[4];
  if (prerelease !== undefined) {
    for (const id of prerelease.split('.')) {
      if (id.length === 0) {
        throw new WrapperError('invalid distribution version: prerelease identifiers must be non-empty');
      }
      if (/^[0-9]+$/.test(id) && id.length > 1 && id[0] === '0') {
        throw new WrapperError('invalid distribution version: numeric prerelease identifiers must not have leading zeros');
      }
    }
  }
  return {
    version,
    isPrerelease: prerelease !== undefined,
  };
}

// Resolve the package.json version into the release distribution version the
// wrapper runs. Development placeholders fail closed: only published packages
// carry a release version.
export function resolveReleaseVersion(packageVersion) {
  if (typeof packageVersion !== 'string' || packageVersion.length === 0) {
    throw new WrapperError('invalid package version: package.json has no version string');
  }
  if (packageVersion === DEV_PACKAGE_VERSION) {
    throw new WrapperError(
      `package version ${DEV_PACKAGE_VERSION} is a development placeholder; ` +
        'run the published promptpacket package whose version matches the release tag',
    );
  }
  parseDistributionVersion(packageVersion);
  return packageVersion;
}

export function tagFromDistributionVersion(version) {
  parseDistributionVersion(version);
  return `v${version}`;
}

// Map a strict release tag to its distribution version (tag minus leading v).
// Callers validate the tag with the shared Go guardrail first; this defensive
// check keeps a malformed tag from ever reaching a registry/package step.
export function distributionVersionFromTag(tag) {
  if (typeof tag !== 'string' || !tag.startsWith('v')) {
    throw new WrapperError('invalid release tag: must start with "v" followed by MAJOR.MINOR.PATCH');
  }
  const version = tag.slice(1);
  parseDistributionVersion(version);
  return version;
}

export function expectedVersionLine(version) {
  parseDistributionVersion(version);
  return `${PACKAGE_NAME} v${version}`;
}

export function releaseAssetsBaseUrl(version) {
  const tag = tagFromDistributionVersion(version);
  return `https://github.com/${GITHUB_REPO}/releases/download/${tag}`;
}
