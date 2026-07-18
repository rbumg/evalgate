# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.0] - 2026-07-18

### Added

- `evalgate run` and `evalgate validate` commands with a documented exit-code
  contract: 0 pass, 1 regression, 2 infrastructure or usage error.
- Golden suite definitions in YAML: named suites of cases with plain-prompt or
  full-messages inputs, per-case `required` flag, and load-time validation.
- Deterministic checks: `exact`, `contains`, `not_contains`, `regex`, and
  `numeric_range`.
- `json_schema` check validating a deliberate subset of JSON Schema: `type`,
  `required`, `properties`, `items`, and `enum`, with nesting.
- `llm_judge` pointwise check scoring responses 1-5 against a rubric, and
  `llm_judge_pairwise` comparing against the recorded baseline response with
  position-swap debiasing (candidate must win in both presentation orders;
  ties break toward the baseline).
- Concurrent runner with configurable worker count, target-endpoint RPS
  limiting, and `--repeat` with mean or median score aggregation and majority
  pass voting.
- Committed `baseline.json` written by `--update-baseline`, recording per-case
  scores, pass state, and raw responses; gate rules for failed required cases,
  required-case regressions, and aggregate drop beyond `--tolerance`, with new
  and removed cases surfaced in the report.
- Report renderers: terminal table, GitHub-flavored Markdown, and JSON, with
  optional `--output` file.
- OpenAI-compatible chat client with exponential backoff and jitter on 429/5xx
  and transport errors, optional seed passthrough, and separate judge
  endpoint/model/key flags.
- Composite GitHub Action (`action.yml`), Dockerfile, CI workflow, Makefile,
  and example suites.

[Unreleased]: https://github.com/rbumg/evalgate/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/rbumg/evalgate/releases/tag/v0.1.0
