// Package runner executes suites against a model endpoint: a bounded worker
// pool, an optional request rate limit, and per-case repeats for flaky evals.
package runner

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/rbumg/evalgate/internal/check"
	"github.com/rbumg/evalgate/internal/config"
	"github.com/rbumg/evalgate/internal/llm"
)

// Options controls execution.
type Options struct {
	Concurrency int     // parallel cases; default 4
	RPS         float64 // target-request rate limit; 0 = unlimited
	Repeat      int     // runs per case; default 1
	Aggregate   string  // "mean" (default) or "median" across repeats
}

// CaseResult is one case's aggregated outcome.
type CaseResult struct {
	Suite    string         `json:"suite"`
	ID       string         `json:"id"`
	Required bool           `json:"required"`
	Score    float64        `json:"score"` // aggregated across repeats, in [0, 1]
	Pass     bool           `json:"pass"`  // passed in a strict majority of repeats
	Runs     int            `json:"runs"`
	Checks   []check.Result `json:"checks"` // from the last run
	Response string         `json:"-"`      // last response, recorded into baselines
	Err      error          `json:"-"`
}

// SuiteResult is one suite's outcome.
type SuiteResult struct {
	Name  string       `json:"name"`
	Score float64      `json:"score"` // mean of case scores
	Cases []CaseResult `json:"cases"`
}

// Results is a full run.
type Results struct {
	Suites    []SuiteResult `json:"suites"`
	Aggregate float64       `json:"aggregate"` // mean over all cases, flat
	Errors    []string      `json:"errors,omitempty"`
}

// Run executes all suites. baselineResponses maps "suite/case" to the
// response recorded in the baseline, consumed by llm_judge_pairwise checks.
// An error in Results.Errors means infrastructure failure (endpoint or judge
// unreachable after retries), not a failed check.
func Run(ctx context.Context, suites []config.Suite, target, judge llm.Chatter,
	baselineResponses map[string]string, opts Options) Results {

	if opts.Concurrency <= 0 {
		opts.Concurrency = 4
	}
	if opts.Repeat <= 0 {
		opts.Repeat = 1
	}
	if opts.Aggregate == "" {
		opts.Aggregate = "mean"
	}

	lim := newLimiter(opts.RPS)
	defer lim.stop()

	type job struct{ si, ci int }
	jobs := make(chan job)
	out := make([][]CaseResult, len(suites))
	for i, s := range suites {
		out[i] = make([]CaseResult, len(s.Cases))
	}

	var wg sync.WaitGroup
	for w := 0; w < opts.Concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				s := suites[j.si]
				c := s.Cases[j.ci]
				baseResp := baselineResponses[s.Name+"/"+c.ID]
				out[j.si][j.ci] = runCase(ctx, s.Name, c, target, judge, baseResp, lim, opts)
			}
		}()
	}
	for si := range suites {
		for ci := range suites[si].Cases {
			jobs <- job{si, ci}
		}
	}
	close(jobs)
	wg.Wait()

	var res Results
	var all []float64
	for si, s := range suites {
		sr := SuiteResult{Name: s.Name, Cases: out[si]}
		var scores []float64
		for _, cr := range sr.Cases {
			if cr.Err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s/%s: %v", cr.Suite, cr.ID, cr.Err))
				continue
			}
			scores = append(scores, cr.Score)
			all = append(all, cr.Score)
		}
		sr.Score = mean(scores)
		res.Suites = append(res.Suites, sr)
	}
	res.Aggregate = mean(all)
	return res
}

func runCase(ctx context.Context, suiteName string, c config.Case, target, judge llm.Chatter,
	baseResp string, lim *limiter, opts Options) CaseResult {

	cr := CaseResult{Suite: suiteName, ID: c.ID, Required: c.Required, Runs: opts.Repeat}

	scorers := make([]check.Scorer, 0, len(c.Checks))
	for _, ck := range c.Checks {
		s, err := check.New(ck, check.Options{
			Judge:            judge,
			CaseInput:        c.Input.Text(),
			BaselineResponse: baseResp,
		})
		if err != nil {
			cr.Err = err
			return cr
		}
		scorers = append(scorers, s)
	}

	var runScores []float64
	passes := 0
	for i := 0; i < opts.Repeat; i++ {
		if err := lim.wait(ctx); err != nil {
			cr.Err = err
			return cr
		}
		resp, err := target.Chat(ctx, c.Input.ToMessages())
		if err != nil {
			cr.Err = err
			return cr
		}
		cr.Response = resp

		var checks []check.Result
		var sum float64
		pass := true
		for _, s := range scorers {
			r, err := s.Score(ctx, resp)
			if err != nil {
				cr.Err = err
				return cr
			}
			checks = append(checks, r)
			sum += r.Score
			pass = pass && r.Pass
		}
		cr.Checks = checks
		runScores = append(runScores, sum/float64(len(scorers)))
		if pass {
			passes++
		}
	}

	switch opts.Aggregate {
	case "median":
		cr.Score = median(runScores)
	default:
		cr.Score = mean(runScores)
	}
	cr.Pass = passes*2 > opts.Repeat
	return cr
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

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// limiter is a simple ticker-fed rate limiter shared by all workers.
type limiter struct {
	ticker *time.Ticker
}

func newLimiter(rps float64) *limiter {
	if rps <= 0 {
		return &limiter{}
	}
	return &limiter{ticker: time.NewTicker(time.Duration(float64(time.Second) / rps))}
}

func (l *limiter) wait(ctx context.Context) error {
	if l.ticker == nil {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-l.ticker.C:
		return nil
	}
}

func (l *limiter) stop() {
	if l.ticker != nil {
		l.ticker.Stop()
	}
}
