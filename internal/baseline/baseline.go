// Package baseline reads, writes, and compares committed baseline files.
package baseline

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"time"

	"github.com/rbumg/evalgate/internal/runner"
)

// eps absorbs float noise when comparing scores.
const eps = 1e-9

// File is the on-disk baseline format (baseline.json).
type File struct {
	Version   int              `json:"version"`
	CreatedAt string           `json:"created_at"`
	Aggregate float64          `json:"aggregate"`
	Suites    map[string]Suite `json:"suites"`
}

// Suite holds one suite's recorded scores.
type Suite struct {
	Score float64         `json:"score"`
	Cases map[string]Case `json:"cases"`
}

// Case holds one case's recorded outcome. Response is kept so that
// llm_judge_pairwise checks can compare future candidates against it.
type Case struct {
	Score    float64 `json:"score"`
	Pass     bool    `json:"pass"`
	Required bool    `json:"required,omitempty"`
	Response string  `json:"response,omitempty"`
}

// FromResults converts a run into a baseline.
func FromResults(r runner.Results) File {
	f := File{
		Version:   1,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Aggregate: round(r.Aggregate),
		Suites:    map[string]Suite{},
	}
	for _, s := range r.Suites {
		bs := Suite{Score: round(s.Score), Cases: map[string]Case{}}
		for _, c := range s.Cases {
			bs.Cases[c.ID] = Case{
				Score:    round(c.Score),
				Pass:     c.Pass,
				Required: c.Required,
				Response: c.Response,
			}
		}
		f.Suites[s.Name] = bs
	}
	return f
}

func round(x float64) float64 { return math.Round(x*1e6) / 1e6 }

// Load reads a baseline file. A missing file returns os.ErrNotExist.
func Load(path string) (File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return File{}, err
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

// Save writes the baseline with stable formatting for clean diffs.
func (f File) Save(path string) error {
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// Responses returns recorded responses keyed "suite/case".
func (f File) Responses() map[string]string {
	m := map[string]string{}
	for name, s := range f.Suites {
		for id, c := range s.Cases {
			if c.Response != "" {
				m[name+"/"+id] = c.Response
			}
		}
	}
	return m
}

// SuiteDelta is a per-suite score comparison.
type SuiteDelta struct {
	Name       string  `json:"name"`
	Score      float64 `json:"score"`
	Baseline   float64 `json:"baseline"`
	Delta      float64 `json:"delta"`
	InBaseline bool    `json:"in_baseline"`
}

// Comparison is the gate decision plus everything a report needs to explain it.
type Comparison struct {
	HasBaseline bool    `json:"has_baseline"`
	Tolerance   float64 `json:"tolerance"`

	// Aggregate over all current cases.
	Aggregate float64 `json:"aggregate"`
	// Aggregates over cases present in both runs — the pair the gate compares.
	CommonNew float64 `json:"common_new"`
	CommonOld float64 `json:"common_old"`
	Delta     float64 `json:"delta"` // CommonNew - CommonOld

	Suites       []SuiteDelta `json:"suites"`
	NewCases     []string     `json:"new_cases,omitempty"`
	RemovedCases []string     `json:"removed_cases,omitempty"`

	Failed  bool     `json:"failed"`
	Reasons []string `json:"reasons,omitempty"`
}

// Compare applies the gate rules:
//
//  1. Any required case that fails its checks fails the run, baseline or not.
//  2. With a baseline: any required case whose score drops below its recorded
//     score fails the run.
//  3. With a baseline: if the aggregate over common cases drops by more than
//     tolerance, the run fails. A drop exactly equal to tolerance passes.
//
// New cases are graded by their checks but have no delta; removed cases are
// reported so a silently shrinking dataset is visible, but do not fail the run.
func Compare(r runner.Results, base *File, tolerance float64) Comparison {
	c := Comparison{
		HasBaseline: base != nil,
		Tolerance:   tolerance,
		Aggregate:   r.Aggregate,
	}

	// Rule 1: required cases must pass their checks.
	for _, s := range r.Suites {
		for _, cr := range s.Cases {
			if cr.Err == nil && cr.Required && !cr.Pass {
				c.Failed = true
				c.Reasons = append(c.Reasons,
					fmt.Sprintf("required case %s/%s failed its checks (score %.3f)", s.Name, cr.ID, cr.Score))
			}
		}
	}

	if base == nil {
		c.CommonNew = r.Aggregate
		for _, s := range r.Suites {
			c.Suites = append(c.Suites, SuiteDelta{Name: s.Name, Score: s.Score})
		}
		return c
	}

	var commonNew, commonOld []float64
	for _, s := range r.Suites {
		bs, suiteKnown := base.Suites[s.Name]
		sd := SuiteDelta{Name: s.Name, Score: s.Score, InBaseline: suiteKnown}
		if suiteKnown {
			sd.Baseline = bs.Score
			sd.Delta = s.Score - bs.Score
		}
		c.Suites = append(c.Suites, sd)

		for _, cr := range s.Cases {
			if cr.Err != nil {
				continue
			}
			key := s.Name + "/" + cr.ID
			bc, caseKnown := bs.Cases[cr.ID]
			if !suiteKnown || !caseKnown {
				c.NewCases = append(c.NewCases, key)
				continue
			}
			commonNew = append(commonNew, cr.Score)
			commonOld = append(commonOld, bc.Score)
			// Rule 2: required cases may not regress against their own record.
			if cr.Required && cr.Score < bc.Score-eps {
				c.Failed = true
				c.Reasons = append(c.Reasons,
					fmt.Sprintf("required case %s regressed: %.3f -> %.3f", key, bc.Score, cr.Score))
			}
		}
	}

	// Removed cases: in the baseline but not in the current run.
	current := map[string]bool{}
	for _, s := range r.Suites {
		for _, cr := range s.Cases {
			current[s.Name+"/"+cr.ID] = true
		}
	}
	for name, bs := range base.Suites {
		for id := range bs.Cases {
			if !current[name+"/"+id] {
				c.RemovedCases = append(c.RemovedCases, name+"/"+id)
			}
		}
	}
	sort.Strings(c.NewCases)
	sort.Strings(c.RemovedCases)

	c.CommonNew = mean(commonNew)
	c.CommonOld = mean(commonOld)
	c.Delta = c.CommonNew - c.CommonOld

	// Rule 3: aggregate tolerance over common cases.
	if len(commonNew) > 0 && c.CommonOld-c.CommonNew > tolerance+eps {
		c.Failed = true
		c.Reasons = append(c.Reasons,
			fmt.Sprintf("aggregate over common cases dropped %.4f -> %.4f (tolerance %.4f)",
				c.CommonOld, c.CommonNew, tolerance))
	}
	return c
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var sum float64
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}
