// Package check implements the pluggable scorers that grade a model response.
package check

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/rbumg/evalgate/internal/config"
	"github.com/rbumg/evalgate/internal/llm"
)

// Result is the outcome of one check against one response.
type Result struct {
	Type   string  `json:"type"`
	Score  float64 `json:"score"` // in [0, 1]
	Pass   bool    `json:"pass"`
	Detail string  `json:"detail,omitempty"`
}

// Scorer grades a response. Score returns an error only for infrastructure
// failures (e.g. the judge endpoint is down); a response that merely fails
// the check returns Pass=false with a nil error.
type Scorer interface {
	Type() string
	Score(ctx context.Context, response string) (Result, error)
}

// Options carries per-case context a scorer may need.
type Options struct {
	Judge            llm.Chatter // required for llm_judge and llm_judge_pairwise
	CaseInput        string      // flat text of the case input, shown to judges
	BaselineResponse string      // recorded baseline response, for pairwise
}

// New builds a Scorer for one validated check definition.
func New(cfg config.Check, opts Options) (Scorer, error) {
	switch cfg.Type {
	case "exact":
		return &textScorer{typ: cfg.Type, want: cfg.Value, caseSensitive: cfg.CaseSensitive}, nil
	case "contains":
		return &textScorer{typ: cfg.Type, want: cfg.Value, caseSensitive: cfg.CaseSensitive}, nil
	case "not_contains":
		return &textScorer{typ: cfg.Type, want: cfg.Value, caseSensitive: cfg.CaseSensitive}, nil
	case "regex":
		re, err := regexp.Compile(cfg.Pattern)
		if err != nil {
			return nil, err
		}
		return &regexScorer{re: re}, nil
	case "numeric_range":
		return &numericScorer{min: cfg.Min, max: cfg.Max}, nil
	case "json_schema":
		s, err := compileSchema(cfg.Schema)
		if err != nil {
			return nil, fmt.Errorf("json_schema: %w", err)
		}
		return &schemaScorer{schema: s}, nil
	case "llm_judge":
		if opts.Judge == nil {
			return nil, fmt.Errorf("llm_judge check requires a judge endpoint (--judge-model)")
		}
		return &pointwiseJudge{judge: opts.Judge, rubric: cfg.Rubric, input: opts.CaseInput, minScore: cfg.MinScore}, nil
	case "llm_judge_pairwise":
		if opts.Judge == nil {
			return nil, fmt.Errorf("llm_judge_pairwise check requires a judge endpoint (--judge-model)")
		}
		return &pairwiseJudge{judge: opts.Judge, rubric: cfg.Rubric, input: opts.CaseInput, baseline: opts.BaselineResponse}, nil
	default:
		return nil, fmt.Errorf("unknown check type %q", cfg.Type)
	}
}

func binary(typ string, pass bool, detail string) Result {
	score := 0.0
	if pass {
		score = 1.0
	}
	return Result{Type: typ, Score: score, Pass: pass, Detail: detail}
}

// normalize collapses all whitespace runs to single spaces, trims, and
// lowercases unless caseSensitive.
func normalize(s string, caseSensitive bool) string {
	s = strings.Join(strings.Fields(s), " ")
	if !caseSensitive {
		s = strings.ToLower(s)
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

type textScorer struct {
	typ           string
	want          string
	caseSensitive bool
}

func (t *textScorer) Type() string { return t.typ }

func (t *textScorer) Score(_ context.Context, response string) (Result, error) {
	got := normalize(response, t.caseSensitive)
	want := normalize(t.want, t.caseSensitive)
	switch t.typ {
	case "exact":
		if got == want {
			return binary(t.typ, true, ""), nil
		}
		return binary(t.typ, false, fmt.Sprintf("want %q, got %q", truncate(want, 120), truncate(got, 120))), nil
	case "contains":
		if strings.Contains(got, want) {
			return binary(t.typ, true, ""), nil
		}
		return binary(t.typ, false, fmt.Sprintf("response does not contain %q", truncate(want, 120))), nil
	case "not_contains":
		if !strings.Contains(got, want) {
			return binary(t.typ, true, ""), nil
		}
		return binary(t.typ, false, fmt.Sprintf("response contains forbidden %q", truncate(want, 120))), nil
	}
	return Result{}, fmt.Errorf("unreachable text scorer type %q", t.typ)
}

type regexScorer struct {
	re *regexp.Regexp
}

func (r *regexScorer) Type() string { return "regex" }

func (r *regexScorer) Score(_ context.Context, response string) (Result, error) {
	if r.re.MatchString(response) {
		return binary("regex", true, ""), nil
	}
	return binary("regex", false, fmt.Sprintf("response does not match /%s/", r.re.String())), nil
}

var numberRe = regexp.MustCompile(`-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?`)

type numericScorer struct {
	min, max *float64
}

func (n *numericScorer) Type() string { return "numeric_range" }

func (n *numericScorer) Score(_ context.Context, response string) (Result, error) {
	m := numberRe.FindString(response)
	if m == "" {
		return binary("numeric_range", false, "no number found in response"), nil
	}
	v, err := strconv.ParseFloat(m, 64)
	if err != nil {
		return binary("numeric_range", false, fmt.Sprintf("unparseable number %q", m)), nil
	}
	if n.min != nil && v < *n.min {
		return binary("numeric_range", false, fmt.Sprintf("%g < min %g", v, *n.min)), nil
	}
	if n.max != nil && v > *n.max {
		return binary("numeric_range", false, fmt.Sprintf("%g > max %g", v, *n.max)), nil
	}
	return binary("numeric_range", true, fmt.Sprintf("extracted %g", v)), nil
}
