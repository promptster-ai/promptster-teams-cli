#!/usr/bin/env node
// Should this PR squash-merge without a human?
//
// Cursor Cloud Agents open a DRAFT PR before they finish testing (they have to:
// the environment asks them to push a pre-testing revision). CI can go green on
// that draft while the agent is still proving the change against the scratch
// stack. Auto-merging on CI alone would land unverified agent work.
//
// Draft is the verification gate. Ready-for-review means the agent (or a human)
// ran verify-teams-cli. That is still a self-attestation — it is not a substitute
// for CI or for CodeRabbit. GitHub then squash-merges only when:
//
//   1. The named CI jobs are green AND came from github-actions running the
//      expected workflow PATHS (not a same-name job in a PR-added workflow).
//   2. Those workflow files were not edited in the PR — otherwise the PR can
//      gut ci.yml, keep the job names, and present a trivial success.
//   3. CodeRabbit's own check finished on THIS head SHA, its latest review
//      approves that SHA, and none of its review threads is still open. A
//      thread counts as closed only if CodeRabbit resolved it or the code
//      under it changed (outdated): anyone with write access can click
//      Resolve, so a resolve by the PR's author alone proves nothing. CodeRabbit approves only
//      once nothing it raised is open (request_changes_workflow in
//      .coderabbit.yaml); its approval of an earlier commit says nothing
//      about a later push. (Greptile, which this gate read before, was
//      dropped on 2026-12-01.)
//   4. A verify-teams-cli attestation from a trusted author names THIS head SHA.
//      Ready-for-review was only ever a self-attestation that nothing read;
//      this makes it a machine-checked one. It does not prove the agent drove the app — it
//      cannot — but it does turn a silent omission into an explicit claim,
//      and it kills the stale-proof case: verify commit A, push commit B, and
//      the attestation no longer matches the head SHA.
//
// Fail closed: a missing name, a missing app, no CodeRabbit approval of this SHA, a
// missing or stale verification attestation, or a privileged-path edit does
// not merge.

export const REQUIRED_CHECKS = [
  {
    name: 'build & test (ubuntu-latest)',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/ci.yml',
  },
  {
    name: 'build & test (macos-latest)',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/ci.yml',
  },
  {
    name: 'autostart smoke (ubuntu-latest)',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/ci.yml',
  },
  {
    name: 'autostart smoke (windows-latest)',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/ci.yml',
  },
  {
    name: 'race & coverage',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/ci.yml',
  },
  {
    name: 'lint (gofmt, vet, staticcheck)',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/ci.yml',
  },
  {
    name: 'npm platform lists in lockstep',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/ci.yml',
  },
  {
    name: 'gosec (SAST)',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/ci.yml',
  },
  {
    name: 'govulncheck (deps + stdlib CVEs)',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/ci.yml',
  },
  {
    name: 'installer signature verification',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/ci.yml',
  },
  {
    name: 'progress-schema migrations declare their replay cost',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/ci.yml',
  },
  {
    name: 'audit (no surveillance/anti-cheat logic)',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/ci.yml',
  },
  {
    name: 'CodeQL analyze (go)',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/codeql.yml',
  },
  {
    name: 'gitleaks',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/secret-scan.yml',
  },
  {
    name: 'Verification map anchors',
    appSlug: 'github-actions',
    workflowPath: '.github/workflows/verify-map.yml',
  },
  {
    // CodeRabbit's own check run on the head: completed means it finished
    // reviewing THIS commit. Its approval alone doesn't say that: it approves
    // the moment its last thread is resolved, stamped with whatever the head
    // is then, even a push it hasn't reviewed yet.
    name: 'CodeRabbit',
    appSlug: 'coderabbitai',
  },
];

export const REQUIRED_CHECK_NAMES = REQUIRED_CHECKS.map((c) => c.name);

// A PR that edits these is changing the merge policy or the checks that
// authorize it. Automerge must not land that class of change.
export const PRIVILEGED_PATHS = [
  '.github/workflows/automerge.yml',
  '.github/workflows/ci.yml',
  '.github/workflows/codeql.yml',
  '.github/workflows/secret-scan.yml',
  '.github/workflows/verify-map.yml',
  'scripts/automerge.mjs',
  'scripts/automerge-decision.mjs',
];

// CodeRabbit's GitHub App login. A human can't take a name ending in [bot].
export const CODERABBIT_LOGIN = 'coderabbitai[bot]';

// Who is allowed to attest. GitHub's author_association on a PR comment.
// THIS REPO IS PUBLIC: anyone with a GitHub account can comment on a PR here,
// so without this check the proof-of-drive claim is forgeable by a stranger
// today — not hypothetically. (promptster-backend, where this gate came from,
// is private, so the same code is latent there; the hole is in the DESIGN, not
// the repo.) CONTRIBUTOR is deliberately absent: it means "has had a PR merged
// here before", not "is trusted now".
export const TRUSTED_ATTESTER_ASSOCIATIONS = ['OWNER', 'MEMBER', 'COLLABORATOR'];

// An agent posts this as a PR comment after it has driven verify-teams-cli.
// The SHA is what makes it worth anything: it has to name the commit being
// merged, so a proof cannot be inherited by a later push.
//
//   gh pr comment <N> --body "<!-- verified: verify-teams-cli sha=$(git rev-parse HEAD) -->"
export const VERIFICATION_MARKER =
  /<!--\s*verified:\s*verify-teams-cli\s+sha=([0-9a-f]{7,40})\s*-->/i;

/**
 * @param {object} input
 * @returns {{ merge: boolean, reason: string }}
 */
export function shouldAutomerge(input) {
  const required = input.requiredChecks ?? REQUIRED_CHECKS;

  if (input.fromFork) return { merge: false, reason: 'fork PR — never auto-merge untrusted code' };
  if (input.state !== 'open') return { merge: false, reason: `state is ${input.state}` };
  if (input.merged) return { merge: false, reason: 'already merged' };
  if (input.isDraft) {
    return {
      merge: false,
      reason: 'draft — verification gate; mark ready only after verify-teams-cli proof',
    };
  }
  if (input.baseRef !== input.expectedBaseRef) {
    return { merge: false, reason: `base is ${input.baseRef}, not ${input.expectedBaseRef}` };
  }
  if (input.mergeable === false) {
    return { merge: false, reason: 'GitHub says not mergeable (conflicts or blocked)' };
  }

  const privilegedHit = (input.changedFiles ?? []).filter((f) =>
    (input.privilegedPaths ?? PRIVILEGED_PATHS).includes(f),
  );
  if (privilegedHit.length) {
    return {
      merge: false,
      reason: `privileged path changed (${privilegedHit.join(', ')}) — human merge required`,
    };
  }

  for (const spec of required) {
    const run = latestMatchingRun(input.checkRuns ?? [], spec);
    if (!run) {
      return {
        merge: false,
        reason: `required check has not reported from ${spec.appSlug}${spec.workflowPath ? ` (${spec.workflowPath})` : ''}: ${spec.name}`,
      };
    }
    if (run.status !== 'completed') {
      return { merge: false, reason: `required check still ${run.status}: ${spec.name}` };
    }
    if (run.conclusion !== 'success') {
      return { merge: false, reason: `required check ${run.conclusion}: ${spec.name}` };
    }
  }

  const coderabbitBlock = coderabbitBlocksMerge({
    reviews: input.coderabbitReviews,
    threads: input.coderabbitThreads,
    headSha: input.headSha,
  });
  if (coderabbitBlock) return { merge: false, reason: coderabbitBlock };

  const verificationBlock = verificationBlocksMerge({
    comments: input.comments,
    headSha: input.headSha,
  });
  if (verificationBlock) return { merge: false, reason: verificationBlock };

  return {
    merge: true,
    reason:
      'ready, trusted checks green, CodeRabbit approved this SHA, verify-teams-cli attested for this SHA, no privileged-path edits',
  };
}

export function checkMatchesSpec(run, spec) {
  if (!run || run.name !== spec.name) return false;
  if (run.appSlug !== spec.appSlug) return false;
  if (spec.workflowPath && run.workflowPath !== spec.workflowPath) return false;
  return true;
}

export function latestMatchingRun(checkRuns, spec) {
  let best = null;
  for (const run of checkRuns) {
    if (!checkMatchesSpec(run, spec)) continue;
    if (!best || startedMs(run) >= startedMs(best)) best = run;
  }
  return best;
}

export function coderabbitBlocksMerge({ reviews, threads, headSha } = {}) {
  // reviews: this PR's reviews as { login, state, commitId, submittedAt }.
  // threads: CodeRabbit's review threads as { isResolved, isOutdated,
  // resolvedBy }, or null when they couldn't all be read. Unknowns fail closed.
  if (!headSha) return 'no head SHA to check CodeRabbit\'s approval against — fail closed';
  if (!Array.isArray(reviews)) return 'could not read the PR\'s reviews — fail closed';
  const mine = reviews.filter((r) => r?.login === CODERABBIT_LOGIN && r?.state !== 'PENDING');
  if (!mine.length) return 'CodeRabbit has not reviewed this PR yet';
  // Its LATEST review decides, whatever its state: an approval followed by a
  // comment-only review (findings in its body) is no longer an approval.
  const latest = mine.reduce((a, b) => (submittedMs(b) >= submittedMs(a) ? b : a));
  if (latest.state !== 'APPROVED') {
    return `CodeRabbit's latest review is ${String(latest.state).toLowerCase()}, not an approval`;
  }
  const approved = String(latest.commitId || '').toLowerCase();
  if (approved !== headSha.toLowerCase()) {
    return `CodeRabbit approved ${approved.slice(0, 8) || 'no commit'}, not head ${headSha.slice(0, 8)} — wait for its review of this push`;
  }
  if (!Array.isArray(threads)) return 'could not read CodeRabbit\'s review threads — fail closed';
  const open = openCoderabbitThreads(threads);
  if (open > 0) {
    return `${open} CodeRabbit review thread(s) still open (unresolved, or resolved by someone else with the code unchanged)`;
  }
  return null;
}

// A thread is closed when CodeRabbit resolved it, or when someone resolved it
// after the code under it changed (outdated). A resolve with the code untouched
// by anyone else, such as the PR's own author, leaves it open.
export function openCoderabbitThreads(threads) {
  return threads.filter((t) => {
    if (!t?.isResolved) return true;
    if (String(t.resolvedBy || '').startsWith('coderabbitai')) return false;
    return !t.isOutdated;
  }).length;
}

export function verificationBlocksMerge({
  comments,
  headSha,
  trustedAssociations = TRUSTED_ATTESTER_ASSOCIATIONS,
} = {}) {
  if (!headSha) return 'no head SHA to check a verification attestation against — fail closed';
  const claimed = [];
  let untrusted = 0;
  for (const comment of comments ?? []) {
    const m = VERIFICATION_MARKER.exec(comment?.body || '');
    if (!m) continue;
    // Association is checked BEFORE the SHA, so a stranger posting the right
    // SHA is still a stranger. An entry with no association at all is
    // untrusted: fail closed rather than trusting a field the caller forgot.
    if (!trustedAssociations.includes(comment?.authorAssociation)) {
      untrusted += 1;
      continue;
    }
    claimed.push(m[1].toLowerCase());
  }
  if (!claimed.length) {
    if (untrusted) {
      return `the only verify-teams-cli attestation on this PR is from an untrusted author — anyone can comment, so only ${trustedAssociations.join('/')} counts`;
    }
    return 'no verify-teams-cli attestation on this PR — run verify-teams-cli and post one';
  }
  const head = headSha.toLowerCase();
  // Accept an abbreviated SHA, but only as a prefix of the real head. `git
  // rev-parse HEAD` gives 40; a human pasting 7 should not be punished for it.
  const matched = claimed.some((sha) => head.startsWith(sha));
  if (!matched) {
    return `verify-teams-cli attestation is for ${claimed.join(', ')}, not head ${head.slice(0, 8)} — re-verify after the last push`;
  }
  return null;
}

function startedMs(run) {
  if (!run.startedAt) return 0;
  const t = Date.parse(run.startedAt);
  return Number.isFinite(t) ? t : 0;
}

function submittedMs(review) {
  const t = Date.parse(review?.submittedAt ?? '');
  return Number.isFinite(t) ? t : 0;
}
