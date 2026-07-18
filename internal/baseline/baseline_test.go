package baseline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rbumg/evalgate/internal/runner"
)

func results(cases ...runner.CaseResult) runner.Results {
	bySuite := map[string][]runner.CaseResult{}
	var order []string
	for _, c := range cases {
		if _, seen := bySuite[c.Suite]; !seen {
			order = append(order, c.Suite)
		}
		bySuite[c.Suite] = append(bySuite[c.Suite], c)
	}
	var r runner.Results
	var all []float64
	for _, name := range order {
		var scores []float64
		for _, c := range bySuite[name] {
			scores = append(scores, c.Score)
			all = append(all, c.Score)
		}
		r.Suites = append(r.Suites, runner.SuiteResult{Name: name, Score: mean(scores), Cases: bySuite[name]})
	}
	r.Aggregate = mean(all)
	return r
}

func c(suite, id string, score float64, required, pass bool) runner.CaseResult {
	return runner.CaseResult{Suite: suite, ID: id, Score: score, Required: required, Pass: pass, Runs: 1}
}

func baseOf(r runner.Results) *File {
	f := FromResults(r)
	return &f
}

func TestRoundTrip(t *testing.T) {
	r := results(
		c("s1", "a", 1.0, true, true),
		c("s1", "b", 0.5, false, false),
	)
	r.Suites[0].Cases[0].Response = "the response"

	path := filepath.Join(t.TempDir(), "baseline.json")
	if err := FromResults(r).Save(path); err != nil {
		t.Fatal(err)
	}
	f, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if f.Version != 1 || f.Aggregate != 0.75 {
		t.Fatalf("loaded %+v", f)
	}
	bc := f.Suites["s1"].Cases["a"]
	if bc.Score != 1.0 || !bc.Required || bc.Response != "the response" {
		t.Fatalf("case a = %+v", bc)
	}
	if got := f.Responses()["s1/a"]; got != "the response" {
		t.Fatalf("Responses() = %q", got)
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if !os.IsNotExist(err) {
		t.Fatalf("want not-exist error, got %v", err)
	}
}

func TestCompareNoBaseline(t *testing.T) {
	r := results(c("s", "a", 1.0, true, true))
	cmp := Compare(r, nil, 0.01)
	if cmp.HasBaseline || cmp.Failed {
		t.Fatalf("no baseline should pass when checks pass: %+v", cmp)
	}
}

func TestCompareRequiredCheckFailureWithoutBaseline(t *testing.T) {
	r := results(c("s", "a", 0.0, true, false))
	cmp := Compare(r, nil, 0.01)
	if !cmp.Failed {
		t.Fatal("failed required case must fail even without a baseline")
	}
	if len(cmp.Reasons) != 1 || !strings.Contains(cmp.Reasons[0], "s/a") {
		t.Fatalf("reasons = %v", cmp.Reasons)
	}
}

func TestCompareImprovement(t *testing.T) {
	base := baseOf(results(c("s", "a", 0.5, true, true)))
	cmp := Compare(results(c("s", "a", 0.9, true, true)), base, 0.01)
	if cmp.Failed {
		t.Fatalf("improvement must pass: %+v", cmp)
	}
	if cmp.Delta < 0.4-1e-9 || cmp.Delta > 0.4+1e-9 {
		t.Fatalf("delta = %v", cmp.Delta)
	}
}

func TestCompareToleranceBoundary(t *testing.T) {
	base := baseOf(results(
		c("s", "a", 1.0, false, true),
		c("s", "b", 1.0, false, true),
	))
	tests := []struct {
		name     string
		newScore float64 // for case a; case b stays at 1.0
		tol      float64
		fail     bool
	}{
		{"drop within tolerance", 0.98, 0.02, false},     // agg drop 0.01
		{"drop exactly tolerance", 0.96, 0.02, false},    // agg drop 0.02 == tol: passes
		{"drop just beyond tolerance", 0.94, 0.02, true}, // agg drop 0.03
		{"zero tolerance any drop fails", 0.999, 0, true},
		{"zero tolerance no drop passes", 1.0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := results(
				c("s", "a", tt.newScore, false, true),
				c("s", "b", 1.0, false, true),
			)
			cmp := Compare(r, base, tt.tol)
			if cmp.Failed != tt.fail {
				t.Fatalf("failed = %v, want %v (reasons: %v)", cmp.Failed, tt.fail, cmp.Reasons)
			}
		})
	}
}

func TestCompareRequiredRegression(t *testing.T) {
	base := baseOf(results(
		c("s", "req", 1.0, true, true),
		c("s", "other", 0.0, false, false),
	))
	// Aggregate actually improves, but the required case slipped: still fails.
	r := results(
		c("s", "req", 0.75, true, true),
		c("s", "other", 1.0, false, true),
	)
	cmp := Compare(r, base, 0.5)
	if !cmp.Failed {
		t.Fatal("required regression must fail even when aggregate improves")
	}
	if !strings.Contains(strings.Join(cmp.Reasons, "\n"), "s/req regressed") {
		t.Fatalf("reasons = %v", cmp.Reasons)
	}
}

func TestCompareNonRequiredDropWithinToleranceIsFine(t *testing.T) {
	base := baseOf(results(c("s", "a", 1.0, false, true)))
	cmp := Compare(results(c("s", "a", 0.995, false, true)), base, 0.01)
	if cmp.Failed {
		t.Fatalf("non-required small drop within tolerance must pass: %+v", cmp)
	}
}

func TestCompareNewCase(t *testing.T) {
	base := baseOf(results(c("s", "a", 1.0, false, true)))
	r := results(
		c("s", "a", 1.0, false, true),
		c("s", "brand-new", 0.2, false, false), // failing but not required
	)
	cmp := Compare(r, base, 0.01)
	if cmp.Failed {
		t.Fatalf("new non-required case must not fail the gate: %+v", cmp)
	}
	if len(cmp.NewCases) != 1 || cmp.NewCases[0] != "s/brand-new" {
		t.Fatalf("new cases = %v", cmp.NewCases)
	}
	// New case is excluded from the common aggregate.
	if cmp.CommonNew != 1.0 || cmp.CommonOld != 1.0 {
		t.Fatalf("common aggregates = %v vs %v", cmp.CommonNew, cmp.CommonOld)
	}
	// But a new *required* case that fails its checks does gate.
	r2 := results(
		c("s", "a", 1.0, false, true),
		c("s", "brand-new", 0.2, true, false),
	)
	if cmp := Compare(r2, base, 0.01); !cmp.Failed {
		t.Fatal("new required failing case must fail the gate")
	}
}

func TestCompareNewSuite(t *testing.T) {
	base := baseOf(results(c("s", "a", 1.0, false, true)))
	r := results(
		c("s", "a", 1.0, false, true),
		c("s2", "x", 0.5, false, true),
	)
	cmp := Compare(r, base, 0.01)
	if cmp.Failed {
		t.Fatalf("new suite must not fail: %+v", cmp)
	}
	if len(cmp.NewCases) != 1 || cmp.NewCases[0] != "s2/x" {
		t.Fatalf("new cases = %v", cmp.NewCases)
	}
	var s2 *SuiteDelta
	for i := range cmp.Suites {
		if cmp.Suites[i].Name == "s2" {
			s2 = &cmp.Suites[i]
		}
	}
	if s2 == nil || s2.InBaseline {
		t.Fatalf("s2 should be reported as not in baseline: %+v", cmp.Suites)
	}
}

func TestCompareRemovedCase(t *testing.T) {
	base := baseOf(results(
		c("s", "a", 1.0, false, true),
		c("s", "gone", 0.4, false, true),
	))
	cmp := Compare(results(c("s", "a", 1.0, false, true)), base, 0.01)
	if cmp.Failed {
		t.Fatalf("removed case must not fail the gate: %+v", cmp)
	}
	if len(cmp.RemovedCases) != 1 || cmp.RemovedCases[0] != "s/gone" {
		t.Fatalf("removed = %v", cmp.RemovedCases)
	}
	// Removed case must not drag the common-aggregate comparison.
	if cmp.CommonOld != 1.0 {
		t.Fatalf("common old = %v, want 1.0", cmp.CommonOld)
	}
}
