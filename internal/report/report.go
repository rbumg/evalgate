// Package report renders run results as a terminal table, markdown for PR
// comments, or JSON for machines.
package report

import (
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/rbumg/evalgate/internal/baseline"
	"github.com/rbumg/evalgate/internal/runner"
)

func verdict(failed bool) string {
	if failed {
		return "FAIL"
	}
	return "PASS"
}

// Text renders the human-readable table.
func Text(r runner.Results, c baseline.Comparison) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 2, 4, 2, ' ', 0)

	fmt.Fprintln(w, "SUITE\tCASE\tSCORE\tSTATUS\tNOTE")
	newCases := toSet(c.NewCases)
	for _, s := range r.Suites {
		for _, cr := range s.Cases {
			status := "PASS"
			note := ""
			switch {
			case cr.Err != nil:
				status = "ERROR"
				note = cr.Err.Error()
			case !cr.Pass:
				status = "FAIL"
				note = firstFailure(cr)
			}
			if newCases[s.Name+"/"+cr.ID] {
				note = strings.TrimSpace("new case " + note)
			}
			fmt.Fprintf(w, "%s\t%s\t%.3f\t%s\t%s\n", s.Name, cr.ID, cr.Score, status, note)
		}
	}
	w.Flush()

	fmt.Fprintf(&b, "\naggregate: %.4f", c.Aggregate)
	if c.HasBaseline {
		fmt.Fprintf(&b, "  (common cases: %.4f vs baseline %.4f, delta %+.4f, tolerance %.4f)",
			c.CommonNew, c.CommonOld, c.Delta, c.Tolerance)
	} else {
		b.WriteString("  (no baseline; checks only)")
	}
	b.WriteString("\n")
	if len(c.RemovedCases) > 0 {
		fmt.Fprintf(&b, "removed since baseline: %s\n", strings.Join(c.RemovedCases, ", "))
	}
	for _, reason := range c.Reasons {
		fmt.Fprintf(&b, "regression: %s\n", reason)
	}
	for _, e := range r.Errors {
		fmt.Fprintf(&b, "error: %s\n", e)
	}
	fmt.Fprintf(&b, "result: %s\n", verdict(c.Failed))
	return b.String()
}

// Markdown renders a PR-comment / step-summary report.
func Markdown(r runner.Results, c baseline.Comparison) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## evalgate: %s\n\n", verdict(c.Failed))

	if c.HasBaseline {
		fmt.Fprintf(&b, "Aggregate **%.4f** | common cases %.4f vs baseline %.4f (Δ %+.4f, tolerance %.4f)\n\n",
			c.Aggregate, c.CommonNew, c.CommonOld, c.Delta, c.Tolerance)
	} else {
		fmt.Fprintf(&b, "Aggregate **%.4f** — no baseline, checks only\n\n", c.Aggregate)
	}

	for _, reason := range c.Reasons {
		fmt.Fprintf(&b, "- ❌ %s\n", reason)
	}
	if len(c.Reasons) > 0 {
		b.WriteString("\n")
	}

	b.WriteString("### Suites\n\n")
	if c.HasBaseline {
		b.WriteString("| Suite | Score | Baseline | Δ |\n|---|---:|---:|---:|\n")
		for _, s := range c.Suites {
			if s.InBaseline {
				fmt.Fprintf(&b, "| %s | %.4f | %.4f | %+.4f |\n", s.Name, s.Score, s.Baseline, s.Delta)
			} else {
				fmt.Fprintf(&b, "| %s | %.4f | — | — |\n", s.Name, s.Score)
			}
		}
	} else {
		b.WriteString("| Suite | Score |\n|---|---:|\n")
		for _, s := range c.Suites {
			fmt.Fprintf(&b, "| %s | %.4f |\n", s.Name, s.Score)
		}
	}
	b.WriteString("\n")

	var failed []runner.CaseResult
	for _, s := range r.Suites {
		for _, cr := range s.Cases {
			if cr.Err == nil && !cr.Pass {
				failed = append(failed, cr)
			}
		}
	}
	if len(failed) > 0 {
		b.WriteString("### Failed cases\n\n")
		for _, cr := range failed {
			fmt.Fprintf(&b, "<details><summary><code>%s/%s</code> — score %.3f</summary>\n\n", cr.Suite, cr.ID, cr.Score)
			b.WriteString("| Check | Score | Pass | Detail |\n|---|---:|:---:|---|\n")
			for _, ck := range cr.Checks {
				mark := "✅"
				if !ck.Pass {
					mark = "❌"
				}
				fmt.Fprintf(&b, "| %s | %.2f | %s | %s |\n", ck.Type, ck.Score, mark, mdEscape(ck.Detail))
			}
			b.WriteString("\n</details>\n\n")
		}
	}

	if len(c.NewCases) > 0 {
		fmt.Fprintf(&b, "New cases (no baseline yet): %s\n\n", codeList(c.NewCases))
	}
	if len(c.RemovedCases) > 0 {
		fmt.Fprintf(&b, "Removed since baseline: %s\n\n", codeList(c.RemovedCases))
	}
	for _, e := range r.Errors {
		fmt.Fprintf(&b, "- ⚠️ infrastructure error: %s\n", mdEscape(e))
	}
	return b.String()
}

// JSON renders the machine-readable report.
func JSON(r runner.Results, c baseline.Comparison) ([]byte, error) {
	out := struct {
		Pass       bool                `json:"pass"`
		Results    runner.Results      `json:"results"`
		Comparison baseline.Comparison `json:"comparison"`
	}{
		Pass:       !c.Failed,
		Results:    r,
		Comparison: c,
	}
	return json.MarshalIndent(out, "", "  ")
}

func firstFailure(cr runner.CaseResult) string {
	for _, ck := range cr.Checks {
		if !ck.Pass {
			if ck.Detail != "" {
				return ck.Type + ": " + ck.Detail
			}
			return ck.Type + " failed"
		}
	}
	return ""
}

func toSet(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

func codeList(xs []string) string {
	quoted := make([]string, len(xs))
	for i, x := range xs {
		quoted[i] = "`" + x + "`"
	}
	return strings.Join(quoted, ", ")
}

func mdEscape(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}
