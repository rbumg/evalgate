package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rbumg/evalgate/internal/config"
	"github.com/rbumg/evalgate/internal/llm"
)

// mockModel is an httptest OpenAI-compatible server that answers by looking
// up the last user message in a reply table. Replies can be functions of the
// call count for that prompt, to simulate flakiness.
type mockModel struct {
	srv                   *httptest.Server
	mu                    sync.Mutex
	replies               map[string]func(call int) string
	counts                map[string]int
	inFlight, maxInFlight int
}

func newMockModel(t *testing.T) *mockModel {
	m := &mockModel{
		replies: map[string]func(call int) string{},
		counts:  map[string]int{},
	}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.inFlight++
		if m.inFlight > m.maxInFlight {
			m.maxInFlight = m.inFlight
		}
		m.mu.Unlock()
		defer func() {
			m.mu.Lock()
			m.inFlight--
			m.mu.Unlock()
		}()

		var req struct {
			Messages []config.Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("mock decode: %v", err)
		}
		prompt := req.Messages[len(req.Messages)-1].Content
		// Tiny delay so concurrent requests overlap measurably.
		time.Sleep(5 * time.Millisecond)

		m.mu.Lock()
		fn, ok := m.replies[prompt]
		call := m.counts[prompt]
		m.counts[prompt]++
		m.mu.Unlock()

		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		out := map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": fn(call)}}}}
		json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockModel) fixed(prompt, reply string) {
	m.replies[prompt] = func(int) string { return reply }
}

func (m *mockModel) client() *llm.Client {
	return &llm.Client{BaseURL: m.srv.URL, Model: "mock", RetryBase: time.Millisecond}
}

func promptCase(id, prompt string, checks ...config.Check) config.Case {
	return config.Case{ID: id, Input: config.Input{Prompt: prompt}, Checks: checks}
}

func contains(v string) config.Check { return config.Check{Type: "contains", Value: v} }

func TestRunTwoSuites(t *testing.T) {
	m := newMockModel(t)
	m.fixed("p1", "alpha")
	m.fixed("p2", "beta")
	m.fixed("p3", "wrong")

	suites := []config.Suite{
		{Name: "s1", Cases: []config.Case{
			promptCase("a", "p1", contains("alpha")),
			promptCase("b", "p2", contains("beta")),
		}},
		{Name: "s2", Cases: []config.Case{
			promptCase("c", "p3", contains("gamma")),
		}},
	}
	res := Run(context.Background(), suites, m.client(), nil, nil, Options{})
	if len(res.Errors) != 0 {
		t.Fatalf("errors: %v", res.Errors)
	}
	if len(res.Suites) != 2 {
		t.Fatalf("suites = %d", len(res.Suites))
	}
	if res.Suites[0].Score != 1.0 || res.Suites[1].Score != 0.0 {
		t.Fatalf("suite scores = %v, %v", res.Suites[0].Score, res.Suites[1].Score)
	}
	if want := 2.0 / 3.0; res.Aggregate < want-1e-9 || res.Aggregate > want+1e-9 {
		t.Fatalf("aggregate = %v, want %v", res.Aggregate, want)
	}
	// Responses are captured for baseline recording.
	if res.Suites[0].Cases[0].Response != "alpha" {
		t.Fatalf("response not captured: %+v", res.Suites[0].Cases[0])
	}
	// Order is preserved regardless of scheduling.
	if res.Suites[0].Cases[0].ID != "a" || res.Suites[0].Cases[1].ID != "b" {
		t.Fatalf("case order not preserved: %+v", res.Suites[0].Cases)
	}
}

func TestRunConcurrency(t *testing.T) {
	m := newMockModel(t)
	var cases []config.Case
	for _, p := range []string{"p1", "p2", "p3", "p4", "p5", "p6"} {
		m.fixed(p, "ok")
		cases = append(cases, promptCase("case-"+p, p, contains("ok")))
	}
	suites := []config.Suite{{Name: "s", Cases: cases}}
	res := Run(context.Background(), suites, m.client(), nil, nil, Options{Concurrency: 3})
	if len(res.Errors) != 0 {
		t.Fatalf("errors: %v", res.Errors)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.maxInFlight < 2 {
		t.Fatalf("expected overlapping requests with concurrency 3, max in-flight was %d", m.maxInFlight)
	}
	if m.maxInFlight > 3 {
		t.Fatalf("concurrency 3 exceeded: max in-flight %d", m.maxInFlight)
	}
}

func TestRepeatMeanAndMedian(t *testing.T) {
	m := newMockModel(t)
	// Flaky: passes on calls 0 and 2, fails on call 1.
	m.replies["flaky"] = func(call int) string {
		if call == 1 {
			return "bad"
		}
		return "good"
	}

	suites := []config.Suite{{Name: "s", Cases: []config.Case{
		promptCase("f", "flaky", contains("good")),
	}}}

	res := Run(context.Background(), suites, m.client(), nil, nil, Options{Repeat: 3, Aggregate: "mean"})
	got := res.Suites[0].Cases[0]
	if want := 2.0 / 3.0; got.Score < want-1e-9 || got.Score > want+1e-9 {
		t.Fatalf("mean score = %v, want %v", got.Score, want)
	}
	if !got.Pass {
		t.Fatal("2/3 passing runs should pass by majority")
	}
	if got.Runs != 3 {
		t.Fatalf("runs = %d", got.Runs)
	}

	m.counts = map[string]int{} // reset call counter
	res = Run(context.Background(), suites, m.client(), nil, nil, Options{Repeat: 3, Aggregate: "median"})
	got = res.Suites[0].Cases[0]
	if got.Score != 1.0 {
		t.Fatalf("median of {1, 0, 1} = %v, want 1", got.Score)
	}
}

func TestRepeatMajorityFail(t *testing.T) {
	m := newMockModel(t)
	m.replies["flaky"] = func(call int) string {
		if call == 0 {
			return "good"
		}
		return "bad"
	}
	suites := []config.Suite{{Name: "s", Cases: []config.Case{
		promptCase("f", "flaky", contains("good")),
	}}}
	res := Run(context.Background(), suites, m.client(), nil, nil, Options{Repeat: 3})
	if res.Suites[0].Cases[0].Pass {
		t.Fatal("1/3 passing runs must not pass")
	}
}

func TestInfraErrorSurfaces(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	client := &llm.Client{BaseURL: srv.URL, Model: "mock", MaxRetries: 1, RetryBase: time.Millisecond}

	suites := []config.Suite{{Name: "s", Cases: []config.Case{
		promptCase("x", "p", contains("y")),
	}}}
	res := Run(context.Background(), suites, client, nil, nil, Options{})
	if len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "s/x") {
		t.Fatalf("want one infra error for s/x, got %v", res.Errors)
	}
}

func TestBaselineResponsesReachPairwise(t *testing.T) {
	m := newMockModel(t)
	m.fixed("p", "candidate answer")

	// Judge that always prefers the baseline, wherever it appears.
	judgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []config.Message `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		prompt := req.Messages[len(req.Messages)-1].Content
		verdict := `{"winner": "B"}`
		a := prompt[strings.Index(prompt, "RESPONSE A:"):strings.Index(prompt, "RESPONSE B:")]
		if strings.Contains(a, "recorded baseline") {
			verdict = `{"winner": "A"}`
		}
		out := map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": verdict}}}}
		json.NewEncoder(w).Encode(out)
	}))
	defer judgeSrv.Close()
	judge := &llm.Client{BaseURL: judgeSrv.URL, Model: "judge", RetryBase: time.Millisecond}

	suites := []config.Suite{{Name: "s", Cases: []config.Case{
		promptCase("x", "p", config.Check{Type: "llm_judge_pairwise", Rubric: "better"}),
	}}}
	res := Run(context.Background(), suites, m.client(), judge,
		map[string]string{"s/x": "recorded baseline"}, Options{})
	if len(res.Errors) != 0 {
		t.Fatalf("errors: %v", res.Errors)
	}
	cr := res.Suites[0].Cases[0]
	if cr.Pass || cr.Score != 0 {
		t.Fatalf("baseline should have won both orders: %+v", cr)
	}
}
