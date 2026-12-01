import { test } from 'node:test';
import assert from 'node:assert/strict';

import {
  CODERABBIT_LOGIN,
  PRIVILEGED_PATHS,
  REQUIRED_CHECK_NAMES,
  REQUIRED_CHECKS,
  TRUSTED_ATTESTER_ASSOCIATIONS,
  VERIFICATION_MARKER,
  coderabbitBlocksMerge,
  openCoderabbitThreads,
  shouldAutomerge,
  verificationBlocksMerge,
} from '../automerge-decision.mjs';

const HEAD_SHA = 'f5eabde6ebc60d622fdc963031d1c74310b28e46';
const attested = (sha = HEAD_SHA, authorAssociation = 'OWNER') => [
  { body: `<!-- verified: verify-teams-cli sha=${sha} -->\nDrove it.`, authorAssociation },
];
const said = (body, authorAssociation = 'OWNER') => ({ body, authorAssociation });

// The check name + workflow path a spoofing PR would most want to imitate.
const CI_NAME = 'race & coverage';
const CI_PATH = '.github/workflows/ci.yml';

function trustedSuccess() {
  return REQUIRED_CHECKS.map((spec, i) => ({
    name: spec.name,
    appSlug: spec.appSlug,
    workflowPath: spec.workflowPath,
    status: 'completed',
    conclusion: 'success',
    startedAt: new Date(Date.parse('2026-09-16T21:00:00Z') + i * 60_000).toISOString(),
  }));
}

const approval = (sha = HEAD_SHA, at = '2026-09-16T22:00:00Z', state = 'APPROVED') => ({
  login: 'coderabbitai[bot]',
  state,
  commitId: sha,
  submittedAt: at,
});
const CLEAN_CODERABBIT = { coderabbitReviews: [approval()], coderabbitThreads: [] };

function decide(overrides = {}) {
  return shouldAutomerge({
    isDraft: false,
    state: 'open',
    merged: false,
    fromFork: false,
    baseRef: 'main',
    expectedBaseRef: 'main',
    mergeable: true,
    checkRuns: trustedSuccess(),
    changedFiles: ['README.md'],
    headSha: HEAD_SHA,
    comments: attested(),
    ...CLEAN_CODERABBIT,
    ...overrides,
  });
}

test('merges a ready same-repo PR once trusted checks and CodeRabbit pass', () => {
  const r = decide();
  assert.equal(r.merge, true, r.reason);
});

test('refuses a draft even when CI and CodeRabbit are green', () => {
  const r = decide({ isDraft: true });
  assert.equal(r.merge, false);
  assert.match(r.reason, /draft/);
});

test('refuses a fork PR even when it is ready and green', () => {
  const r = decide({ fromFork: true });
  assert.equal(r.merge, false);
  assert.match(r.reason, /fork/);
});

test('refuses until every required check has reported from the trusted app', () => {
  const r = decide({ checkRuns: trustedSuccess().slice(0, -1) });
  assert.equal(r.merge, false);
  assert.match(r.reason, /has not reported/);
  assert.ok(r.reason.includes(REQUIRED_CHECK_NAMES.at(-1)), r.reason);
});

test('a same-name success from the wrong app does not authorize a merge', () => {
  const runs = trustedSuccess().map((r) =>
    r.name === CI_NAME ? { ...r, appSlug: 'malicious-app' } : r,
  );
  const r = decide({ checkRuns: runs });
  assert.equal(r.merge, false);
  assert.match(r.reason, /github-actions/);
});

test('a same-name success from a different workflow file does not count', () => {
  const runs = trustedSuccess().map((r) =>
    r.name === CI_NAME ? { ...r, workflowPath: '.github/workflows/looks-green.yml' } : r,
  );
  const r = decide({ checkRuns: runs });
  assert.equal(r.merge, false);
  assert.match(r.reason, /ci\.yml/);
});

test('a later spoofed same-name run does not beat the trusted one', () => {
  const trusted = trustedSuccess();
  const spoof = {
    name: CI_NAME,
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/looks-green.yml',
    status: 'completed',
    conclusion: 'success',
    startedAt: '2026-09-16T23:00:00Z',
  };
  const r = decide({ checkRuns: [...trusted, spoof] });
  assert.equal(r.merge, true, r.reason);
});

test('refuses when the PR edits a privileged workflow or automerge script', () => {
  const r = decide({ changedFiles: ['.github/workflows/codeql.yml', 'README.md'] });
  assert.equal(r.merge, false);
  assert.match(r.reason, /privileged path/);
  assert.ok(r.reason.includes('.github/workflows/codeql.yml'), r.reason);
});

test('every privileged path really blocks, one at a time', () => {
  for (const p of PRIVILEGED_PATHS) {
    const r = decide({ changedFiles: [p] });
    assert.equal(r.merge, false, p);
    assert.match(r.reason, /privileged path/);
  }
});

test('refuses a required check that is still in progress', () => {
  const runs = trustedSuccess();
  runs[runs.length - 1] = { ...runs[runs.length - 1], status: 'in_progress', conclusion: null };
  const r = decide({ checkRuns: runs });
  assert.equal(r.merge, false);
  assert.match(r.reason, /in_progress/);
});

test('refuses a required check that failed', () => {
  const runs = trustedSuccess();
  runs[runs.length - 1] = { ...runs[runs.length - 1], conclusion: 'failure' };
  const r = decide({ checkRuns: runs });
  assert.equal(r.merge, false);
  assert.match(r.reason, /failure/);
});

test('a later successful trusted rerun beats an older trusted failure', () => {
  const runs = trustedSuccess();
  const failed = {
    ...runs[runs.length - 1],
    conclusion: 'failure',
    startedAt: '2026-09-16T20:00:00Z',
  };
  const r = decide({ checkRuns: [...runs, failed] });
  assert.equal(r.merge, true, r.reason);
});

test('an unrelated failing check does not block', () => {
  const r = decide({
    checkRuns: [
      ...trustedSuccess(),
      {
        name: 'Lint the docs nobody reads',
        appSlug: 'github-actions',
        workflowPath: CI_PATH,
        status: 'completed',
        conclusion: 'failure',
        startedAt: '2026-09-16T21:11:00Z',
      },
    ],
  });
  assert.equal(r.merge, true, r.reason);
});

test('refuses a PR that is not targeting main', () => {
  const r = decide({ baseRef: 'staging' });
  assert.equal(r.merge, false);
  assert.match(r.reason, /staging/);
});

test('refuses when GitHub says the PR is not mergeable', () => {
  const r = decide({ mergeable: false });
  assert.equal(r.merge, false);
  assert.match(r.reason, /not mergeable/);
});

test('null mergeable does not block a green ready PR', () => {
  const r = decide({ mergeable: null });
  assert.equal(r.merge, true, r.reason);
});

test('refuses closed and already-merged PRs', () => {
  assert.equal(decide({ state: 'closed' }).merge, false);
  assert.equal(decide({ merged: true }).merge, false);
});

test('refuses a PR with no verify-teams-cli attestation', () => {
  const r = decide({ comments: [said('nice work'), said('LGTM, merging soon')] });
  assert.equal(r.merge, false);
  assert.match(r.reason, /no verify-teams-cli attestation/);
});

test('refuses an attestation for an earlier commit — verify A, push B', () => {
  const r = decide({ comments: attested('678d8411026e5d58cb43ea3bb8a91adc546ddafb') });
  assert.equal(r.merge, false);
  assert.match(r.reason, /re-verify after the last push/);
});

test('accepts an abbreviated SHA that prefixes the real head', () => {
  const r = decide({ comments: attested(HEAD_SHA.slice(0, 7)) });
  assert.equal(r.merge, true, r.reason);
});

test('an abbreviated SHA that is not a prefix of head does not count', () => {
  const r = decide({ comments: attested('deadbee') });
  assert.equal(r.merge, false);
  assert.match(r.reason, /not head/);
});

test('the attestation is found among many unrelated comments', () => {
  const r = decide({
    comments: [said('lgtm'), ...attested(), said('one more thought')],
  });
  assert.equal(r.merge, true, r.reason);
});

test('a sibling repo attestation does not satisfy this gate', () => {
  const r = decide({
    comments: [said(`<!-- verified: verify-backend sha=${HEAD_SHA} -->`)],
  });
  assert.equal(r.merge, false);
  assert.match(r.reason, /no verify-teams-cli attestation/);
});

test('an attestation from a stranger does not authorize a merge', () => {
  // Three of these repos are PUBLIC. Anyone with a GitHub account can comment
  // on a PR, so the marker alone is forgeable; the author is what makes it a
  // claim by someone attached to the repository.
  const r = decide({ comments: attested(HEAD_SHA, 'NONE') });
  assert.equal(r.merge, false);
  assert.match(r.reason, /untrusted author/);
});

test('CONTRIBUTOR is not enough to attest', () => {
  // "has had a PR merged here once" is not "is trusted now".
  const r = decide({ comments: attested(HEAD_SHA, 'CONTRIBUTOR') });
  assert.equal(r.merge, false);
  assert.match(r.reason, /untrusted author/);
});

test('an attestation with no author association at all fails closed', () => {
  const r = decide({ comments: [{ body: attested()[0].body }] });
  assert.equal(r.merge, false);
  assert.match(r.reason, /untrusted author/);
});

test('every trusted association may attest', () => {
  for (const assoc of TRUSTED_ATTESTER_ASSOCIATIONS) {
    const r = decide({ comments: attested(HEAD_SHA, assoc) });
    assert.equal(r.merge, true, `${assoc}: ${r.reason}`);
  }
});

test('a trusted attestation still counts alongside a forged one', () => {
  const r = decide({
    comments: [...attested(HEAD_SHA, 'NONE'), ...attested(HEAD_SHA, 'OWNER')],
  });
  assert.equal(r.merge, true, r.reason);
});

test('a stranger cannot pre-empt the real attestation with a wrong SHA', () => {
  const r = decide({ comments: attested('deadbee', 'NONE') });
  assert.equal(r.merge, false);
  assert.match(r.reason, /untrusted author/);
});

test('verificationBlocksMerge fails closed with no head SHA', () => {
  const reason = verificationBlocksMerge({ comments: attested(), headSha: null });
  assert.match(reason, /fail closed/);
});

test('the marker regex is not global — repeated exec must not skip', () => {
  // A /g regex carries lastIndex between calls and would silently miss the
  // second comment in a PR. Guard the flag, not just the behaviour.
  assert.equal(VERIFICATION_MARKER.global, false);
  const body = attested()[0].body;
  assert.ok(VERIFICATION_MARKER.exec(body));
  assert.ok(VERIFICATION_MARKER.exec(body));
});

test('REQUIRED_CHECKS stay in lockstep with this repo\'s real workflow jobs', async () => {
  const { readFileSync } = await import('node:fs');
  const wf = (p) => readFileSync(new URL(`../../${p}`, import.meta.url), 'utf8');

  const wf_ci_yml = wf('.github/workflows/ci.yml');
  const wf_codeql_yml = wf('.github/workflows/codeql.yml');
  const wf_secret_scan_yml = wf('.github/workflows/secret-scan.yml');
  const wf_verify_map_yml = wf('.github/workflows/verify-map.yml');

  assert.match(wf_ci_yml, /name: build & test \(\$\{\{ matrix\.os \}\}\)/);
  assert.match(wf_ci_yml, /os: \[ubuntu-latest, macos-latest\]/);
  assert.match(wf_ci_yml, /name: autostart smoke \(\$\{\{ matrix\.os \}\}\)/);
  assert.match(wf_ci_yml, /os: \[ubuntu-latest, windows-latest\]/);
  assert.match(wf_ci_yml, /name: race & coverage/);
  assert.match(wf_ci_yml, /name: lint \(gofmt, vet, staticcheck\)/);
  assert.match(wf_ci_yml, /name: npm platform lists in lockstep/);
  assert.match(wf_ci_yml, /name: gosec \(SAST\)/);
  assert.match(wf_ci_yml, /name: govulncheck \(deps \+ stdlib CVEs\)/);
  assert.match(wf_ci_yml, /name: installer signature verification/);
  assert.match(wf_ci_yml, /name: progress-schema migrations declare their replay cost/);
  assert.match(wf_ci_yml, /name: audit \(no surveillance\/anti-cheat logic\)/);
  assert.match(wf_codeql_yml, /name: CodeQL analyze \(go\)/);
  assert.match(wf_secret_scan_yml, /name: gitleaks/);
  assert.match(wf_verify_map_yml, /name: Verification map anchors/);

  assert.deepEqual(REQUIRED_CHECK_NAMES.slice(0, -1), [
    'build & test (ubuntu-latest)',
    'build & test (macos-latest)',
    'autostart smoke (ubuntu-latest)',
    'autostart smoke (windows-latest)',
    'race & coverage',
    'lint (gofmt, vet, staticcheck)',
    'npm platform lists in lockstep',
    'gosec (SAST)',
    'govulncheck (deps + stdlib CVEs)',
    'installer signature verification',
    'progress-schema migrations declare their replay cost',
    'audit (no surveillance/anti-cheat logic)',
    'CodeQL analyze (go)',
    'gitleaks',
    'Verification map anchors',
  ]);

  assert.equal(REQUIRED_CHECKS[0].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[0].workflowPath, '.github/workflows/ci.yml');
  assert.equal(REQUIRED_CHECKS[1].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[1].workflowPath, '.github/workflows/ci.yml');
  assert.equal(REQUIRED_CHECKS[2].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[2].workflowPath, '.github/workflows/ci.yml');
  assert.equal(REQUIRED_CHECKS[3].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[3].workflowPath, '.github/workflows/ci.yml');
  assert.equal(REQUIRED_CHECKS[4].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[4].workflowPath, '.github/workflows/ci.yml');
  assert.equal(REQUIRED_CHECKS[5].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[5].workflowPath, '.github/workflows/ci.yml');
  assert.equal(REQUIRED_CHECKS[6].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[6].workflowPath, '.github/workflows/ci.yml');
  assert.equal(REQUIRED_CHECKS[7].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[7].workflowPath, '.github/workflows/ci.yml');
  assert.equal(REQUIRED_CHECKS[8].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[8].workflowPath, '.github/workflows/ci.yml');
  assert.equal(REQUIRED_CHECKS[9].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[9].workflowPath, '.github/workflows/ci.yml');
  assert.equal(REQUIRED_CHECKS[10].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[10].workflowPath, '.github/workflows/ci.yml');
  assert.equal(REQUIRED_CHECKS[11].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[11].workflowPath, '.github/workflows/ci.yml');
  assert.equal(REQUIRED_CHECKS[12].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[12].workflowPath, '.github/workflows/codeql.yml');
  assert.equal(REQUIRED_CHECKS[13].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[13].workflowPath, '.github/workflows/secret-scan.yml');
  assert.equal(REQUIRED_CHECKS[14].appSlug, 'github-actions');
  assert.equal(REQUIRED_CHECKS[14].workflowPath, '.github/workflows/verify-map.yml');

  assert.equal(CODERABBIT_LOGIN, 'coderabbitai[bot]');
  assert.deepEqual(REQUIRED_CHECKS.at(-1), { name: 'CodeRabbit', appSlug: 'coderabbitai' });
  assert.deepEqual(TRUSTED_ATTESTER_ASSOCIATIONS, ['OWNER', 'MEMBER', 'COLLABORATOR']);

  // The decision test has to actually run inside a check the gate requires,
  // or these assertions never fire where it matters.
  assert.match(wf_ci_yml, /automerge-decision\.test\.mjs/);

  for (const p of [
    '.github/workflows/automerge.yml',
    '.github/workflows/ci.yml',
    '.github/workflows/codeql.yml',
    '.github/workflows/secret-scan.yml',
    '.github/workflows/verify-map.yml',
    'scripts/automerge.mjs',
    'scripts/automerge-decision.mjs',
  ]) {
    assert.ok(PRIVILEGED_PATHS.includes(p), p);
  }
  // Every workflow that produces a required github-actions check must be
  // privileged, or a PR can rewrite the job that authorizes it.
  for (const spec of REQUIRED_CHECKS) {
    if (!spec.workflowPath) continue;
    assert.ok(PRIVILEGED_PATHS.includes(spec.workflowPath), spec.workflowPath);
  }
});

test("the automerge workflow runs main's copy of the script, not the PR's", async () => {
  const { readFileSync } = await import('node:fs');
  const wf = readFileSync(
    new URL('../../.github/workflows/automerge.yml', import.meta.url),
    'utf8',
  );
  assert.match(wf, /^on:\n(?:  .*\n)*  pull_request_target:/m);
  assert.equal(
    wf.includes('ref: ${{ github.event.repository.default_branch }}'),
    true,
    'must checkout the default branch, never the PR head',
  );
  assert.equal(wf.includes('github.event.pull_request.head.sha'), false);
  assert.match(
    wf,
    /github\.event\.check_run\.app\.slug == 'coderabbitai'/,
    'check_run must be limited to CodeRabbit — its own (github-actions) check_run would retrigger it forever',
  );
  assert.match(
    wf,
    /github\.event\.review\.user\.login == 'coderabbitai\[bot\]'/,
    "CodeRabbit's approval must retrigger the decision",
  );
  // Actions rejects pull_request_review_thread (webhook-only); listing it makes
  // GitHub refuse the whole file. CodeRabbit's approval covers thread resolution.
  assert.doesNotMatch(wf, /^\s*pull_request_review_thread:/m, 'Actions rejects this trigger');
  assert.doesNotMatch(wf, /github\.event_name == 'pull_request_review_thread'/);
  assert.match(wf, /pull_request_review:\s*\n\s*types: \[submitted\]/, "CodeRabbit's approval must re-run the decision");
  assert.match(wf, /issue_comment:/, 'must retry after an attestation is posted');

  // The PR-visible run is the pull_request_target one (the others execute
  // against main), so it must not share a concurrency group with the
  // comment/review runs that would evict it while it is PENDING —
  // `cancel-in-progress: false` only protects a RUNNING run. Asserted as a
  // whole block on purpose: a patch that drops `concurrency:`/`group:` and
  // leaves an orphaned `cancel-in-progress: false` is still valid YAML (it
  // parses as a key under `on:`) and would otherwise pass silently.
  assert.match(
    wf,
    /^concurrency:\n  group: automerge-\$\{\{[^\n]*\}\}-\$\{\{ github\.event_name \}\}\n  cancel-in-progress: false$/m,
    'concurrency must be a top-level block keyed by event name, queueing not cancelling',
  );
  // main has the workflow before it has the script, for exactly as long as the
  // introducing PR is open. Without this guard the gate goes red on that PR.
  assert.match(
    wf,
    /if \[ ! -f scripts\/automerge\.mjs \]; then/,
    'must no-op when the default branch does not have the script yet',
  );
  // Without this the gate deadlocks: once CI and CodeRabbit have finished there
  // is no event left to fire, so the attestation the decision is waiting for
  // would be posted and never read.
  assert.match(
    wf,
    /contains\(github\.event\.comment\.body, 'verified: verify-teams-cli'\)/,
    'an attestation comment must retrigger the merge decision',
  );
  assert.match(wf, /AUTOMERGE_BASE_REF: main/, 'this repo\'s default branch is main');
});

test('no CodeRabbit review at all does not merge', () => {
  const r = decide({ coderabbitReviews: [] });
  assert.equal(r.merge, false);
  assert.match(r.reason, /not reviewed/);
});

test('reviews that could not be read fail closed', () => {
  const r = decide({ coderabbitReviews: undefined });
  assert.equal(r.merge, false);
  assert.match(r.reason, /fail closed/);
});

test('an approval of an earlier commit does not carry a later push', () => {
  const r = decide({ coderabbitReviews: [approval('0123456789abcdef0123456789abcdef01234567')] });
  assert.equal(r.merge, false);
  assert.match(r.reason, /not head/);
});

test('changes requested after an approval blocks', () => {
  const r = decide({
    coderabbitReviews: [approval(), approval(HEAD_SHA, '2026-09-16T23:00:00Z', 'CHANGES_REQUESTED')],
  });
  assert.equal(r.merge, false);
  assert.match(r.reason, /changes_requested/);
});

test('a comment-only review after the approval is no longer an approval', () => {
  const r = decide({
    coderabbitReviews: [approval(), approval(HEAD_SHA, '2026-09-16T23:00:00Z', 'COMMENTED')],
  });
  assert.equal(r.merge, false);
  assert.match(r.reason, /commented/);
});

test('a later approval of the head clears an earlier request for changes', () => {
  const r = decide({
    coderabbitReviews: [
      approval(HEAD_SHA, '2026-09-16T21:30:00Z', 'CHANGES_REQUESTED'),
      approval(HEAD_SHA, '2026-09-16T22:30:00Z'),
    ],
  });
  assert.equal(r.merge, true, r.reason);
});

test('an approval from anyone but CodeRabbit does not stand in for it', () => {
  const r = decide({
    coderabbitReviews: [{ ...approval(), login: 'coderabbitai' }, { ...approval(), login: 'someone' }],
  });
  assert.equal(r.merge, false);
  assert.match(r.reason, /not reviewed/);
});

const thread = (over = {}) => ({ isResolved: false, isOutdated: false, resolvedBy: null, ...over });

test('an unresolved CodeRabbit thread blocks even with its approval', () => {
  const r = decide({ coderabbitThreads: [thread(), thread()] });
  assert.equal(r.merge, false);
  assert.match(r.reason, /2 CodeRabbit review thread/);
});

test("a thread the PR's author resolved with the code unchanged still blocks", () => {
  const r = decide({ coderabbitThreads: [thread({ isResolved: true, resolvedBy: 'cursor-agent' })] });
  assert.equal(r.merge, false);
  assert.match(r.reason, /resolved by someone else/);
});

test('a thread resolved by CodeRabbit, or resolved after the code changed, is closed', () => {
  assert.equal(
    openCoderabbitThreads([
      thread({ isResolved: true, resolvedBy: 'coderabbitai' }),
      thread({ isResolved: true, resolvedBy: 'pa-arth', isOutdated: true }),
    ]),
    0,
  );
  const r = decide({
    coderabbitThreads: [thread({ isResolved: true, resolvedBy: 'coderabbitai' })],
  });
  assert.equal(r.merge, true, r.reason);
});

test('an outdated thread nobody resolved still blocks', () => {
  assert.equal(openCoderabbitThreads([thread({ isOutdated: true })]), 1);
});

test('threads that could not be read fail closed', () => {
  for (const coderabbitThreads of [null, undefined, 'x', 3]) {
    const r = decide({ coderabbitThreads });
    assert.equal(r.merge, false, String(coderabbitThreads));
    assert.match(r.reason, /fail closed/);
  }
});

test("an approval waits for CodeRabbit's own check to finish on the head", () => {
  const checks = trustedSuccess().map((c) =>
    c.name === 'CodeRabbit' ? { ...c, status: 'in_progress', conclusion: null } : c,
  );
  const r = decide({ checkRuns: checks });
  assert.equal(r.merge, false);
  assert.match(r.reason, /still in_progress: CodeRabbit/);
});

test('coderabbitBlocksMerge fails closed with no head SHA', () => {
  assert.match(coderabbitBlocksMerge({ reviews: [approval()], openThreads: 0 }), /fail closed/);
});

test('a pending (unsubmitted) review is ignored', () => {
  const r = decide({
    coderabbitReviews: [approval(), approval(HEAD_SHA, '2026-09-16T23:00:00Z', 'PENDING')],
  });
  assert.equal(r.merge, true, r.reason);
});
