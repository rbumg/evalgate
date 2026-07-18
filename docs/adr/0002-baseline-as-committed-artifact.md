# ADR 0002: Baseline as a committed artifact

## Status

Accepted

## Context

A regression gate needs something to regress against. The reference point
could live in a database, a CI cache, an artifact store keyed by branch, or
the repository itself. External stores add infrastructure, an auth surface,
and a class of failure modes ("baseline service was down, gate skipped")
that quietly turn a gate into a no-op. They also detach the reference point
from code review: nobody sees the numbers move.

## Decision

The baseline is a single JSON file (`baseline.json` by default) committed
to the repository and updated explicitly via `evalgate run
--update-baseline` (`internal/baseline/baseline.go`).

The file records, per suite and per case, the rounded score, pass/fail,
the `required` flag, and — crucially — the raw model response. Recorded
responses are what `llm_judge_pairwise` compares candidates against
(ADR 0001), so the baseline is both the scoreboard and the golden output
set.

Format choices serve reviewability:

- `json.MarshalIndent` with a trailing newline and scores rounded to six
  decimal places, so diffs are stable and float noise never shows up in
  review.
- A `version` field for forward migration and a `created_at` RFC 3339
  timestamp recording when the baseline was cut.
- A missing baseline file is not an error: the first run grades cases by
  their checks alone, and `--update-baseline` creates the file.

`Compare` treats the committed file as the source of truth: required cases
may not score below their own recorded score, the aggregate over cases
present in both runs may not drop by more than `--tolerance`, and cases
that were removed since the baseline are listed in the report so a
silently shrinking dataset stays visible (without failing the run).

## Consequences

- Baseline changes go through code review like any other change. A PR that
  moves scores shows exactly which cases moved and how the golden
  responses changed.
- The gate has no external dependencies: checkout plus an API key for the
  model endpoint is enough. There is no "baseline store unavailable"
  failure mode.
- Updating the baseline is a deliberate, auditable act. Nothing
  auto-ratchets; a regression cannot become the new normal without a
  commit that says so.
- Recorded responses make the file grow with the dataset and can embed
  prompt/output text that reviewers must treat as potentially sensitive.
  For very large suites, the file will get big before this design needs
  revisiting.
- Comparison is only meaningful between runs of comparable configuration;
  changing the target model and keeping the old baseline is a user
  decision the tool reports (as deltas) but does not police.
