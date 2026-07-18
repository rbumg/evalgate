# ADR 0001: Position-swap pairwise judging

## Status

Accepted

## Context

LLM judges are known to exhibit position bias: when shown two responses to
the same input, they systematically favor one presentation slot (often the
first) independent of quality. A CI gate built on a biased comparison would
either wave regressions through or block good changes, depending on which
slot the candidate happened to occupy.

evalgate's `llm_judge_pairwise` check compares the candidate response
against the response recorded in the committed baseline, so the comparison
result directly decides whether a build fails. A single-order comparison is
not trustworthy enough for that job.

## Decision

Run every pairwise comparison twice with the presentation order swapped
(`internal/check/judge.go`):

1. First call: candidate as RESPONSE A, baseline as RESPONSE B.
2. Second call: baseline as RESPONSE A, candidate as RESPONSE B.

The candidate only wins if the judge prefers it in both orders (`A` then
`B`), and only loses if the judge prefers the baseline in both orders.
Every other combination — an explicit tie in either call, or a split
verdict where the judge follows the slot rather than the content — scores
0.5 and counts as a tie.

Ties break toward the baseline: a tie passes the check ("no regression")
but never counts as an improvement. If no baseline response is recorded
for the case, the check passes with a skip notice directing the user to
`--update-baseline` rather than failing on missing data.

The judge prompt asks for a strict JSON verdict (`{"winner": "A"|"B"|"tie"}`)
and instructs the judge not to reward length, style, or confidence; parsing
tolerates a bare `A`/`B`/`tie` reply as a fallback.

## Consequences

- Position bias cannot flip a gate decision: a judge that always prefers
  slot A produces split verdicts, which resolve to a tie, not a fail.
- Each pairwise check costs two judge calls instead of one. This is a
  deliberate 2x spend for decision stability.
- The scheme is conservative by construction. Genuine but marginal
  improvements often land as ties, so pairwise scores drift upward only
  on clear wins. This is the right default for a regression gate, where
  false failures erode trust faster than missed small wins.
- Verdict agreement across the two orders doubles as a cheap consistency
  signal; a suite full of split verdicts suggests the rubric is too vague
  for the judge model in use.
