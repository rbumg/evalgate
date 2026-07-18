# ADR 0003: Exit-code contract

## Status

Accepted

## Context

evalgate's primary consumer is a CI job step. CI systems make one decision
per step — did the process exit zero? — but operators need to distinguish
"the model got worse" from "the eval run itself broke" (endpoint down, bad
flag, unparseable suite). Collapsing both into exit 1 makes every
infrastructure hiccup look like a quality regression, which trains people
to re-run and ignore the gate.

## Decision

`evalgate` commits to a three-value exit-code contract, documented in the
`cmd/evalgate` package comment and enforced in `realMain`/`cmdRun`:

- **0 — pass.** Suites ran, and the gate rules (ADR 0002) found no
  failure. Also used for successful `--update-baseline`, `validate`,
  `version`, and `help`.
- **1 — regression.** Suites ran to completion, and the gate failed: a
  required case failed its checks, a required case regressed against its
  recorded score, or the aggregate over common cases dropped beyond
  tolerance. Exit 1 is reserved exclusively for `Comparison.Failed`.
- **2 — infrastructure or usage error.** Anything that prevented a
  trustworthy verdict: unknown subcommand or missing/invalid flags,
  unloadable or invalid suite files, an unreadable baseline file, case
  execution errors surfaced by the runner (endpoint failures after
  retries), or failure to write the report or baseline.

The rule of thumb: exit 1 means "the answer is no", exit 2 means "there is
no answer". A run with any case-level execution error exits 2 before any
comparison is rendered, so a partially failed run can never masquerade as
a scored verdict.

## Consequences

- CI workflows can branch on the failure mode: treat exit 1 as a hard
  block with the report posted to the PR, and exit 2 as a retryable
  infrastructure failure that pages the eval owner instead of the PR
  author.
- The contract is part of the public interface. Changing what exits 1
  versus 2 is a breaking change and warrants a major version bump.
- Reserving 1 for real regressions keeps the gate's signal clean; flaky
  endpoints show up as 2s and can be tracked (and retried) separately.
- Errors must be classified at the point they occur. New failure paths
  have to pick a side deliberately — the convenience `fail()` helper in
  `cmdRun` returns 2, so the default for unclassified errors is "no
  verdict", never a false regression.
