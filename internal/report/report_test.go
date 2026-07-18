package report

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/rbumg/evalgate/internal/baseline"
	"github.com/rbumg/evalgate/internal/check"
	"github.com/rbumg/evalgate/internal/runner"
)

func sample() (runner.Results, baseline.Comparison) {
	r := runner.Results{
		Suites: []runner.SuiteResult{
			{Name: "extraction", Score: 0.75, Cases: []runner.CaseResult{
				{Suite: "extraction", ID: "date", Score: 1.0, Pass: true, Runs: 1,
					Checks: []check.Result{{Type: "contains", Score: 1, Pass: true}}},
				{Suite: "extraction", ID: "totals", Score: 0.5, Pass: false, Required: true, Runs: 1,
					Checks: []check.Result{
						{Type: "json_schema", Score: 1, Pass: true},
						{Type: "numeric_range", Score: 0, Pass: false, Detail: "12 < min 50"},
					}},
			}},
		},
		Aggregate: 0.75,
	}
	cmp := baseline.Comparison{
		HasBaseline: true,
		Tolerance:   0.01,
		Aggregate:   0.75,
		CommonNew:   0.75,
		CommonOld:   0.9,
		Delta:       -0.15,
		Suites: []baseline.SuiteDelta{
			{Name: "extraction", Score: 0.75, Baseline: 0.9, Delta: -0.15, InBaseline: true},
		},
		NewCases:     []string{"extraction/fresh"},
		RemovedCases: []string{"extraction/old"},
		Failed:       true,
		Reasons:      []string{"required case extraction/totals failed its checks (score 0.500)"},
	}
	return r, cmp
}

func TestText(t *testing.T) {
	r, cmp := sample()
	out := Text(r, cmp)
	for _, want := range []string{
		"SUITE", "extraction", "totals", "FAIL",
		"numeric_range: 12 < min 50",
		"delta -0.1500",
		"removed since baseline: extraction/old",
		"result: FAIL",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("text report missing %q:\n%s", want, out)
		}
	}
}

func TestMarkdown(t *testing.T) {
	r, cmp := sample()
	out := Markdown(r, cmp)
	for _, want := range []string{
		"## evalgate: FAIL",
		"| Suite | Score | Baseline |",
		"| extraction | 0.7500 | 0.9000 | -0.1500 |",
		"### Failed cases",
		"<code>extraction/totals</code>",
		"| numeric_range | 0.00 | ❌ | 12 < min 50 |",
		"`extraction/fresh`",
		"`extraction/old`",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("markdown report missing %q:\n%s", want, out)
		}
	}
}

func TestMarkdownPassWithoutBaseline(t *testing.T) {
	r, _ := sample()
	r.Suites[0].Cases[1].Pass = true
	cmp := baseline.Comparison{HasBaseline: false, Aggregate: 0.75}
	out := Markdown(r, cmp)
	if !strings.Contains(out, "## evalgate: PASS") || !strings.Contains(out, "no baseline") {
		t.Fatalf("unexpected markdown:\n%s", out)
	}
}

func TestJSON(t *testing.T) {
	r, cmp := sample()
	data, err := JSON(r, cmp)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Pass       bool `json:"pass"`
		Comparison struct {
			Delta float64 `json:"delta"`
		} `json:"comparison"`
		Results struct {
			Aggregate float64 `json:"aggregate"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Pass || decoded.Comparison.Delta != -0.15 || decoded.Results.Aggregate != 0.75 {
		t.Fatalf("decoded = %+v", decoded)
	}
}

func TestMarkdownEscapesPipes(t *testing.T) {
	r, cmp := sample()
	r.Suites[0].Cases[1].Checks[1].Detail = "a|b\nc"
	out := Markdown(r, cmp)
	if !strings.Contains(out, `a\|b c`) {
		t.Fatalf("pipe/newline not escaped:\n%s", out)
	}
}
