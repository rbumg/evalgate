package check

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/rbumg/evalgate/internal/config"
)

// scriptedJudge returns canned replies in order.
type scriptedJudge struct {
	replies []string
	calls   int
	prompts []string
}

func (s *scriptedJudge) Chat(_ context.Context, messages []config.Message) (string, error) {
	s.prompts = append(s.prompts, messages[len(messages)-1].Content)
	if s.calls >= len(s.replies) {
		return "", fmt.Errorf("scriptedJudge: no reply %d", s.calls)
	}
	r := s.replies[s.calls]
	s.calls++
	return r, nil
}

// positionBiasedJudge always prefers whichever response is shown first,
// regardless of content — the pathology position swapping must cancel.
type positionBiasedJudge struct{ calls int }

func (p *positionBiasedJudge) Chat(_ context.Context, _ []config.Message) (string, error) {
	p.calls++
	return `{"winner": "A"}`, nil
}

// contentJudge prefers whichever response contains want, wherever it appears.
type contentJudge struct{ want string }

func (c *contentJudge) Chat(_ context.Context, messages []config.Message) (string, error) {
	prompt := messages[len(messages)-1].Content
	aStart := strings.Index(prompt, "RESPONSE A:")
	bStart := strings.Index(prompt, "RESPONSE B:")
	a := prompt[aStart:bStart]
	b := prompt[bStart:]
	switch {
	case strings.Contains(a, c.want):
		return `{"winner": "A"}`, nil
	case strings.Contains(b, c.want):
		return `{"winner": "B"}`, nil
	default:
		return `{"winner": "tie"}`, nil
	}
}

func TestPointwiseJudge(t *testing.T) {
	tests := []struct {
		name      string
		reply     string
		wantScore float64
		wantPass  bool
		wantErr   bool
	}{
		{"clean json 5", `{"score": 5}`, 1.0, true, false},
		{"clean json 4", `{"score": 4}`, 0.75, true, false},
		{"clean json 1", `{"score": 1}`, 0.0, false, false},
		{"json with prose", "Sure! Here is my rating: {\"score\": 3}", 0.5, false, false},
		{"bare number fallback", "I would rate this a 4 overall.", 0.75, true, false},
		{"out of range", `{"score": 9}`, 0, false, true},
		{"unparseable", "no rating here at all", 0, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := &scriptedJudge{replies: []string{tt.reply}}
			s, err := New(config.Check{Type: "llm_judge", Rubric: "accurate", MinScore: 4},
				Options{Judge: j, CaseInput: "in"})
			if err != nil {
				t.Fatal(err)
			}
			r, err := s.Score(context.Background(), "resp")
			if tt.wantErr {
				if err == nil {
					t.Fatal("want error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if r.Score != tt.wantScore || r.Pass != tt.wantPass {
				t.Fatalf("got score=%v pass=%v, want score=%v pass=%v", r.Score, r.Pass, tt.wantScore, tt.wantPass)
			}
		})
	}
}

func TestPointwiseJudgeMinScoreThreshold(t *testing.T) {
	j := &scriptedJudge{replies: []string{`{"score": 3}`}}
	s, err := New(config.Check{Type: "llm_judge", Rubric: "r", MinScore: 3}, Options{Judge: j})
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Score(context.Background(), "resp")
	if err != nil {
		t.Fatal(err)
	}
	if !r.Pass {
		t.Fatalf("score 3 with min_score 3 should pass, got %+v", r)
	}
}

func newPairwise(t *testing.T, j Options) Scorer {
	t.Helper()
	s, err := New(config.Check{Type: "llm_judge_pairwise", Rubric: "helpful"}, j)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPairwiseCandidateWinsBothOrders(t *testing.T) {
	// Judge prefers the candidate's content regardless of position.
	j := &contentJudge{want: "CANDIDATE"}
	s := newPairwise(t, Options{Judge: j, BaselineResponse: "BASELINE text"})
	r, err := s.Score(context.Background(), "CANDIDATE text")
	if err != nil {
		t.Fatal(err)
	}
	if !r.Pass || r.Score != 1.0 {
		t.Fatalf("consistent candidate preference should win: %+v", r)
	}
}

func TestPairwiseBaselineWinsBothOrders(t *testing.T) {
	j := &contentJudge{want: "BASELINE"}
	s := newPairwise(t, Options{Judge: j, BaselineResponse: "BASELINE text"})
	r, err := s.Score(context.Background(), "CANDIDATE text")
	if err != nil {
		t.Fatal(err)
	}
	if r.Pass || r.Score != 0.0 {
		t.Fatalf("consistent baseline preference should lose: %+v", r)
	}
}

// The core debiasing property: a judge that always votes for the first
// position produces a tie, not a spurious win or loss.
func TestPairwisePositionBiasCancels(t *testing.T) {
	j := &positionBiasedJudge{}
	s := newPairwise(t, Options{Judge: j, BaselineResponse: "baseline"})
	r, err := s.Score(context.Background(), "candidate")
	if err != nil {
		t.Fatal(err)
	}
	if j.calls != 2 {
		t.Fatalf("pairwise must judge twice (swapped), got %d calls", j.calls)
	}
	if r.Score != 0.5 || !r.Pass {
		t.Fatalf("position-biased judge should yield a tie (score 0.5, pass): %+v", r)
	}
	if !strings.Contains(r.Detail, "tie") {
		t.Fatalf("detail should mention tie: %q", r.Detail)
	}
}

func TestPairwiseTieVerdicts(t *testing.T) {
	j := &scriptedJudge{replies: []string{`{"winner": "tie"}`, `{"winner": "tie"}`}}
	s := newPairwise(t, Options{Judge: j, BaselineResponse: "b"})
	r, err := s.Score(context.Background(), "c")
	if err != nil {
		t.Fatal(err)
	}
	if r.Score != 0.5 || !r.Pass {
		t.Fatalf("explicit ties should score 0.5 and pass: %+v", r)
	}
}

func TestPairwiseOrderSwapActuallyHappens(t *testing.T) {
	j := &scriptedJudge{replies: []string{`{"winner": "A"}`, `{"winner": "B"}`}}
	s := newPairwise(t, Options{Judge: j, BaselineResponse: "the-baseline"})
	if _, err := s.Score(context.Background(), "the-candidate"); err != nil {
		t.Fatal(err)
	}
	if len(j.prompts) != 2 {
		t.Fatalf("want 2 judge calls, got %d", len(j.prompts))
	}
	// First call: candidate is A. Second call: candidate is B.
	first, second := j.prompts[0], j.prompts[1]
	if !(strings.Index(first, "the-candidate") < strings.Index(first, "the-baseline")) {
		t.Fatal("first call should present candidate as RESPONSE A")
	}
	if !(strings.Index(second, "the-baseline") < strings.Index(second, "the-candidate")) {
		t.Fatal("second call should present baseline as RESPONSE A")
	}
}

func TestPairwiseSkippedWithoutBaseline(t *testing.T) {
	j := &scriptedJudge{}
	s := newPairwise(t, Options{Judge: j, BaselineResponse: ""})
	r, err := s.Score(context.Background(), "c")
	if err != nil {
		t.Fatal(err)
	}
	if !r.Pass || j.calls != 0 || !strings.Contains(r.Detail, "skipped") {
		t.Fatalf("no baseline response should skip without judge calls: %+v (calls=%d)", r, j.calls)
	}
}

func TestPairwiseUnparseableVerdict(t *testing.T) {
	j := &scriptedJudge{replies: []string{"I refuse to answer."}}
	s := newPairwise(t, Options{Judge: j, BaselineResponse: "b"})
	if _, err := s.Score(context.Background(), "c"); err == nil {
		t.Fatal("unparseable verdict should be an error")
	}
}

func TestParseVerdictForms(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{`{"winner": "A"}`, "A"},
		{`{"winner": "b"}`, "B"},
		{`{"winner": "TIE"}`, "tie"},
		{`The better response is {"winner": "B"} clearly.`, "B"},
		{" A ", "A"},
		{"tie", "tie"},
	}
	for _, tt := range tests {
		got, err := parseVerdict(tt.in)
		if err != nil {
			t.Fatalf("parseVerdict(%q): %v", tt.in, err)
		}
		if got != tt.want {
			t.Fatalf("parseVerdict(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
