# evalgate

Eval regression gates for CI — unit tests for prompts and models.

You commit a golden dataset in YAML: suites of cases, each a prompt (or full
messages array) plus checks its response must satisfy. `evalgate run` sends
every case to any OpenAI-compatible endpoint, scores the responses, compares
against a committed `baseline.json`, and exits nonzero when quality regressed.
A prompt edit, a model bump, or a provider-side change then fails the PR the
same way a broken unit test would, with a markdown report of exactly which
cases moved.

It is a single static binary with a small dependency footprint (stdlib plus a
YAML parser), and ships as a GitHub Action.

## Contents

- [How the gate works](#how-the-gate-works)
- [Defining a suite](#defining-a-suite)
- [Checks](#checks)
- [LLM-as-judge and its biases](#llm-as-judge-and-its-biases)
- [Baselines and flakiness](#baselines-and-flakiness)
- [Running](#running)
- [Output and exit codes](#output-and-exit-codes)
- [GitHub Action](#github-action)
- [Development](#development)
- [Scope and limitations](#scope-and-limitations)

## How the gate works

Each check scores a response in `[0, 1]`. A case's score is the mean of its
check scores; a case passes when every check passes. The aggregate is the mean
over all cases.

`evalgate run --update-baseline` records per-suite and per-case scores (and
responses, for pairwise judging) to `baseline.json`, which you commit. Normal
runs then apply three rules, in order:

1. Any `required: true` case that fails its checks fails the run — baseline or
   not.
2. Any `required: true` case whose score drops below its recorded baseline
   score fails the run.
3. If the aggregate over cases present in both runs drops by more than
   `--tolerance` (default 0.01), the run fails. A drop exactly equal to the
   tolerance passes.

Cases added since the baseline are scored by their checks but have no delta;
cases removed since the baseline are listed in the report so a quietly
shrinking dataset stays visible, but do not fail the run. The tolerance
comparison uses only the intersection, so adding a hard new case cannot
manufacture a fake regression.

## Defining a suite

One suite per YAML file. `input` is either a plain `prompt` (sent as a single
user message) or a `messages` array:

```yaml
suite: support-bot
description: Policy answers from the customer-support assistant.
cases:
  - id: refund-window
    required: true
    input:
      messages:
        - role: system
          content: >
            You are the support assistant for Acme Store. Answer from policy:
            refunds within 30 days of delivery, exchanges within 60 days.
        - role: user
          content: How long do I have to return an item for a refund?
    checks:
      - type: contains
        value: "30 days"
      - type: not_contains
        value: "60 days"   # exchanges, not refunds

  - id: order-status-format
    required: true
    input:
      prompt: >
        Reply with only the order status code for order 7712, chosen from
        SHIPPED, PENDING, or CANCELLED. Assume the order has shipped.
    checks:
      - type: exact
        value: SHIPPED
        case_sensitive: true

  - id: tone-vs-baseline
    input:
      prompt: I have emailed three times about my broken blender and heard nothing.
    checks:
      - type: llm_judge_pairwise
        rubric: >
          Which response better de-escalates: apologizes once, takes ownership,
          and states the single next step the customer should expect?
```

Complete suites live in [`examples/suites/`](examples/suites/). Validation
runs at load time and fails fast: unique ids, exactly one of prompt/messages,
compilable regexes, known check types, judge scores in range.

## Checks

| Type                 | Fields                        | Passes when                                                        |
| -------------------- | ----------------------------- | ------------------------------------------------------------------ |
| `exact`              | `value`, `case_sensitive`     | Normalized response equals normalized value.                       |
| `contains`           | `value`, `case_sensitive`     | Normalized response contains the value.                            |
| `not_contains`       | `value`, `case_sensitive`     | Normalized response does not contain the value.                    |
| `regex`              | `pattern`                     | Go regexp matches the raw response.                                |
| `numeric_range`      | `min`, `max` (either optional)| First number in the response is within bounds (inclusive).         |
| `json_schema`        | `schema`                      | Response parses as JSON and validates against the inline schema.   |
| `llm_judge`          | `rubric`, `min_score` (1–5, default 4) | Judge model rates the response ≥ `min_score`.             |
| `llm_judge_pairwise` | `rubric`                      | Judge does not prefer the baseline response in both orders.        |

Normalization for the text checks collapses whitespace runs and trims; it also
lowercases unless `case_sensitive: true`. `regex` matches the raw response so
anchors and case behave predictably. `json_schema` implements a deliberate
subset of JSON Schema — `type`, `required`, `properties`, `items`, `enum`,
nested arbitrarily — and rejects unknown keywords at load time rather than
silently ignoring them; a JSON object inside a markdown code fence is
tolerated. `numeric_range` extracts the first decimal or scientific-notation
number anywhere in the response.

## LLM-as-judge and its biases

`llm_judge` sends the rubric, the case input, and the response to a judge
model (its own `--judge-endpoint`/`--judge-model`, so you can gate a small
model with a stronger judge) and asks for an integer 1–5, normalized to
`(score − 1) / 4`.

`llm_judge_pairwise` compares the candidate response against the response
recorded in the baseline. Pointwise and pairwise judges have well-documented
failure modes, and the design here targets three of them:

- **Position bias** — judges prefer whichever answer is presented first (or
  last). Every pairwise comparison therefore runs twice with the order
  swapped, and a verdict only counts as a win or loss when the judge agrees in
  *both* orders. A judge that always votes for slot A produces a split verdict
  — a tie — instead of a spurious result. This cancellation is covered by a
  test with a deliberately position-biased mock judge.
- **Verbosity and style bias** — judges reward longer, more confident answers.
  The judge prompt instructs against rewarding length, style, or confidence,
  and rubrics should ask narrow questions ("states the single next step")
  rather than "which is better".
- **Self-preference bias** — models prefer their own outputs. Point
  `--judge-model` at a different model family than the one under evaluation;
  the default (judge = target model) is convenient but the weakest
  configuration.

Ties break toward the baseline: a tie scores 0.5 and passes, so the gate
treats "no worse than the committed behavior" as success and never demands
that the judge invent a preference.

Judge replies are parsed leniently (`{"score": 4}` with surrounding prose is
fine); an unparseable verdict is an infrastructure error (exit 2), not a
silent fail or pass.

## Baselines and flakiness

```sh
evalgate run --model gpt-4.1-mini --update-baseline evals/
git add baseline.json
```

The baseline stores per-case scores and responses. Responses exist solely so
pairwise checks have something to compare against; if you would rather not
commit model outputs, strip the `response` fields and pairwise checks will
skip (pass with a note) until a baseline with responses exists.

Temperature defaults to 0 and `--seed` passes a fixed seed through to
endpoints that honor it, but sampling is not the only noise source. Two knobs
damp the rest:

- `--repeat N` runs each case N times; the case score is the mean (or, with
  `--aggregate median`, the median) across runs, and a case passes only when a
  strict majority of runs pass.
- `--tolerance` absorbs residual aggregate jitter; size it against what
  `--repeat` leaves behind for your dataset, not against zero.

## Running

```sh
go install github.com/rbumg/evalgate/cmd/evalgate@latest

export OPENAI_API_KEY=...
evalgate run --model gpt-4.1-mini --judge-model gpt-4.1 evals/
```

Or with Docker:

```sh
docker build -t evalgate .
docker run --rm -e OPENAI_API_KEY -v "$PWD:/work" -w /work evalgate \
  run --model gpt-4.1-mini evals/
```

Positional arguments are suite files or directories (default `evals`).
`evalgate validate evals/` parses and validates without spending tokens.

| Flag                  | Default                     | Description                                              |
| --------------------- | --------------------------- | -------------------------------------------------------- |
| `--endpoint`          | `https://api.openai.com/v1` | Base URL of the OpenAI-compatible endpoint.              |
| `--model`             | —                           | Model to evaluate (required).                            |
| `--api-key-env`       | `OPENAI_API_KEY`            | Env var holding the API key.                             |
| `--judge-endpoint`    | same as `--endpoint`        | Judge endpoint for `llm_judge*` checks.                  |
| `--judge-model`       | same as `--model`           | Judge model.                                             |
| `--judge-api-key-env` | same as `--api-key-env`     | Env var holding the judge API key.                       |
| `--baseline`          | `baseline.json`             | Baseline file to gate against or write.                  |
| `--update-baseline`   | `false`                     | Write the baseline instead of gating.                    |
| `--tolerance`         | `0.01`                      | Allowed aggregate drop over common cases.                |
| `--repeat`            | `1`                         | Runs per case.                                           |
| `--aggregate`         | `mean`                      | `mean` or `median` across repeats.                       |
| `--concurrency`       | `4`                         | Parallel cases.                                          |
| `--rps`               | `0` (unlimited)             | Max requests/second to the target endpoint.              |
| `--max-retries`       | `3`                         | Retries per request on 429/5xx, exponential backoff.     |
| `--temperature`       | `0`                         | Sampling temperature.                                    |
| `--seed`              | unset                       | Seed passed through when the endpoint supports it.       |
| `--timeout`           | `2m`                        | Per-request timeout.                                     |
| `--format`            | `table`                     | `table`, `markdown`, or `json`.                          |
| `--output`            | stdout                      | Write the report to a file.                              |

## Output and exit codes

`--format table` prints a per-case table plus the gate decision.
`--format markdown` produces a PR-comment-ready report: verdict, per-suite
delta table, collapsible failed-case detail, new/removed cases.
`--format json` emits the full results and comparison for machines.

| Exit | Meaning                                                             |
| ---- | ------------------------------------------------------------------- |
| 0    | Gate passed.                                                        |
| 1    | Regression: a rule in [How the gate works](#how-the-gate-works) tripped. |
| 2    | Infrastructure or usage error: bad config, endpoint unreachable after retries, unparseable judge. |

The 1/2 split matters in CI: exit 1 means the model got worse; exit 2 means
the run itself is untrustworthy and should be retried, not recorded.

## GitHub Action

```yaml
name: evals
on: pull_request

jobs:
  evalgate:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: rbumg/evalgate@v1
        with:
          suites: evals
          baseline: baseline.json
          model: gpt-4.1-mini
          judge-model: gpt-4.1
          api-key: ${{ secrets.OPENAI_API_KEY }}
          tolerance: "0.02"
          repeat: "3"
```

The action builds the pinned version of evalgate, runs the gate, appends the
markdown report to the job step summary, and fails the job on exit 1 or 2.

## Development

```sh
make build        # compile into ./bin
make test         # go test -race ./...
make cover        # tests with coverage summary
make vet          # go vet ./...
make check        # fmt-check + vet + test
```

The test suite runs entirely offline: model and judge endpoints are
`httptest` servers speaking the OpenAI wire format, including scripted judges
for the debiasing tests. Scorers, baseline comparison edge cases (new case,
removed case, tolerance boundary), retry behavior, and the CLI's exit codes
are all covered.

## Scope and limitations

- Chat completions only: no streaming, tool calls, images, or logprobs. The
  gate reads `choices[0].message.content` and nothing else.
- The JSON Schema subset is intentional (`type`, `required`, `properties`,
  `items`, `enum`). If you need `oneOf` or `pattern`, validate downstream; an
  unsupported keyword is a load-time error, never silently ignored.
- LLM judges are a measurement instrument with error bars. Position swapping
  removes one bias; it does not make a weak judge strong or a vague rubric
  precise. Deterministic checks should carry as much of the gate as possible.
- `--repeat` multiplies token cost, and pairwise checks cost two judge calls
  per repeat. Budget accordingly.
- Baseline responses are stored as plain text in `baseline.json`. Do not
  record baselines from datasets whose outputs must not enter the repository.
- The aggregate is an unweighted mean over cases; there is no per-case or
  per-suite weighting yet.

## License

MIT. See [LICENSE](LICENSE).
