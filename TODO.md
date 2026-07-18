# Roadmap

Scoped, in rough priority order. Items graduate to the changelog when they ship.

- [ ] **Embedding-similarity scorer.** A `similarity` check that embeds the
  response and a reference answer and passes above a cosine threshold, for
  free-form answers where regex/contains are too brittle and a judge call is
  too expensive. Needs an embeddings endpoint flag and a cache keyed by text
  hash so repeats don't re-embed.

- [ ] **Judge calibration against human labels.** A `calibrate` subcommand
  that takes a CSV of human-labeled case outcomes and reports judge agreement
  (accuracy, Cohen's kappa) plus the tie/split-verdict rate per rubric, so
  teams know whether a rubric is trustworthy before wiring it into a gate.

- [ ] **Cost tracking per run.** Record token usage from the `usage` field of
  chat responses, attribute it to target vs. judge calls, and surface totals
  in all three report formats. Prerequisite for budget-aware CI (fail fast
  when a run would exceed a per-PR spend cap).

- [ ] **HTML report renderer.** A single-file `--format html` report with
  per-case drill-down (input, response, baseline response, check details),
  suitable for uploading as a CI artifact. No external assets.

- [ ] **Parallel suite sharding.** `--shard k/n` to split cases
  deterministically across CI jobs, plus a `merge` subcommand that combines
  shard JSON reports into one comparison before gating. Aggregate math must
  match the unsharded run exactly.

- [ ] **Baseline pruning.** `--update-baseline` currently rewrites the whole
  file; add a mode that drops recorded responses above a size threshold and a
  lint that warns when baseline.json exceeds a configurable size, per the
  growth concern in ADR 0002.
