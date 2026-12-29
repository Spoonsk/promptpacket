import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const REPO_ROOT = path.resolve(fileURLToPath(new URL('..', import.meta.url)), '..');
const releaseWorkflow = fs.readFileSync(
  path.join(REPO_ROOT, '.github', 'workflows', 'release.yml'),
  'utf8',
);
const ciWorkflow = fs.readFileSync(
  path.join(REPO_ROOT, '.github', 'workflows', 'ci.yml'),
  'utf8',
);

test('release workflow publishes npm from the release tag and manual dispatch only', () => {
  assert.match(releaseWorkflow, /on:\s*\n\s*push:\s*\n\s*tags:\s*\n\s*- 'v\*'/);
  assert.match(releaseWorkflow, /workflow_dispatch:/);
  assert.match(releaseWorkflow, /inputs:\s*\n\s*tag:/);
  assert.equal(
    (releaseWorkflow.match(/secrets\.NPM_TOKEN/g) ?? []).length,
    1,
    'NPM_TOKEN is referenced exactly once, via env',
  );
  assert.equal(
    (releaseWorkflow.match(/secrets\.PYPI_API_TOKEN/g) ?? []).length,
    1,
    'PYPI_API_TOKEN is referenced exactly once, via env',
  );
  assert.match(releaseWorkflow, /NPM_TOKEN: \$\{\{ secrets\.NPM_TOKEN \}\}/);
  assert.match(releaseWorkflow, /PYPI_API_TOKEN: \$\{\{ secrets\.PYPI_API_TOKEN \}\}/);
  assert.match(
    releaseWorkflow,
    /NPM_TRUSTED_PUBLISHING: \$\{\{ vars\.NPM_TRUSTED_PUBLISHING \}\}/,
  );
  assert.match(
    releaseWorkflow,
    /PYPI_TRUSTED_PUBLISHING: \$\{\{ vars\.PYPI_TRUSTED_PUBLISHING \}\}/,
  );
  assert.ok(!releaseWorkflow.includes('pull_request'), 'release workflow must never run on PRs');
  const secretLines = releaseWorkflow
    .split(/\r?\n/)
    .filter((line) => line.includes('secrets.'));
  assert.ok(secretLines.length > 0);
  for (const line of secretLines) {
    assert.match(
      line.trim(),
      /^(NPM_TOKEN: \$\{\{ secrets\.NPM_TOKEN \}\}|PYPI_API_TOKEN: \$\{\{ secrets\.PYPI_API_TOKEN \}\})$/,
      'secrets may only appear as an env value, never in run commands',
    );
  }
});

test('publish-npm job runs after the GitHub Release with least privilege and same-repo guard', () => {
  assert.match(releaseWorkflow, /^\s{2}publish-npm:\s*$/m);
  const jobStart = releaseWorkflow.indexOf('  publish-npm:');
  assert.ok(jobStart > releaseWorkflow.indexOf('  release:'));
  const job = releaseWorkflow.slice(jobStart);
  assert.match(job, /needs: release/);
  assert.match(job, /if: github\.repository == 'Spoonsk\/promptpacket'/);
  assert.match(job, /id-token: write/);
  assert.match(job, /contents: read/);
  assert.match(job, /actions\/setup-node@v7/);
  assert.match(job, /go run \.\/cmd\/release-tag "\$TAG"/);
  assert.match(job, /node --test/);
  assert.match(job, /node npm\/scripts\/publish\.mjs --tag "\$TAG"/);
  assert.ok(!job.includes('npm publish'), 'publishing must live in the audited script, not YAML');
  assert.ok(!job.includes('--token'), 'tokens must never be passed on a command line');
});

test('release workflow manual dispatch uses an explicit tag input with parity checkout', () => {
  assert.match(releaseWorkflow, /TAG: \$\{\{ inputs\.tag \|\| github\.ref_name \}\}/);
  assert.match(
    releaseWorkflow,
    /REF_TYPE: \$\{\{ inputs\.tag != '' && 'tag' \|\| github\.ref_type \}\}/,
  );
  assert.match(releaseWorkflow, /ref: \$\{\{ inputs\.tag \|\| github\.ref \}\}/);
});

test('CI runs offline npm wrapper tests and dry-run packaging on Ubuntu and Windows without secrets', () => {
  assert.match(ciWorkflow, /^\s{2}npm-wrapper:\s*$/m);
  const jobStart = ciWorkflow.indexOf('  npm-wrapper:');
  const job = ciWorkflow.slice(jobStart);
  assert.match(job, /os: \[ubuntu-latest, windows-latest\]/);
  assert.match(job, /actions\/setup-go@v7/);
  assert.match(job, /actions\/setup-node@v7/);
  assert.match(job, /node-version: '24'/);
  assert.match(job, /node --test/);
  assert.match(job, /npm pack --dry-run/);
  assert.match(job, /node npm\/scripts\/publish\.mjs --tag v0\.2\.0 --check-only/);
  assert.ok(!job.includes('publish.mjs --tag "$TAG"'), 'CI must not run the publish path');
  assert.ok(!ciWorkflow.includes('secrets.'), 'PR CI must not reference secrets');
  assert.ok(!ciWorkflow.includes('npm publish'), 'PR CI must never publish');
});
