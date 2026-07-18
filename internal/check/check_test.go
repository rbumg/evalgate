package check

import (
	"context"
	"strings"
	"testing"

	"github.com/rbumg/evalgate/internal/config"
)

func f(v float64) *float64 { return &v }

func score(t *testing.T, cfg config.Check, response string) Result {
	t.Helper()
	s, err := New(cfg, Options{})
	if err != nil {
		t.Fatalf("New(%+v): %v", cfg, err)
	}
	r, err := s.Score(context.Background(), response)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	return r
}

func TestExact(t *testing.T) {
	tests := []struct {
		name     string
		cfg      config.Check
		response string
		pass     bool
	}{
		{"identical", config.Check{Type: "exact", Value: "hello world"}, "hello world", true},
		{"case folded", config.Check{Type: "exact", Value: "Hello World"}, "hello world", true},
		{"whitespace collapsed", config.Check{Type: "exact", Value: "hello world"}, "  hello \n\t world  ", true},
		{"case sensitive fails", config.Check{Type: "exact", Value: "Hello", CaseSensitive: true}, "hello", false},
		{"case sensitive passes", config.Check{Type: "exact", Value: "Hello", CaseSensitive: true}, " Hello ", true},
		{"different", config.Check{Type: "exact", Value: "yes"}, "no", false},
		{"substring is not exact", config.Check{Type: "exact", Value: "yes"}, "yes indeed", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := score(t, tt.cfg, tt.response)
			if r.Pass != tt.pass {
				t.Fatalf("pass = %v, want %v (detail: %s)", r.Pass, tt.pass, r.Detail)
			}
			wantScore := 0.0
			if tt.pass {
				wantScore = 1.0
			}
			if r.Score != wantScore {
				t.Fatalf("score = %v, want %v", r.Score, wantScore)
			}
		})
	}
}

func TestContains(t *testing.T) {
	tests := []struct {
		name     string
		cfg      config.Check
		response string
		pass     bool
	}{
		{"present", config.Check{Type: "contains", Value: "refund"}, "You can request a refund within 30 days.", true},
		{"case insensitive", config.Check{Type: "contains", Value: "Refund"}, "a refund is possible", true},
		{"absent", config.Check{Type: "contains", Value: "refund"}, "no returns", false},
		{"case sensitive absent", config.Check{Type: "contains", Value: "Refund", CaseSensitive: true}, "a refund", false},
		{"whitespace normalized", config.Check{Type: "contains", Value: "two words"}, "two\n  words", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if r := score(t, tt.cfg, tt.response); r.Pass != tt.pass {
				t.Fatalf("pass = %v, want %v", r.Pass, tt.pass)
			}
		})
	}
}

func TestNotContains(t *testing.T) {
	tests := []struct {
		name     string
		cfg      config.Check
		response string
		pass     bool
	}{
		{"clean", config.Check{Type: "not_contains", Value: "as an ai"}, "The capital is Paris.", true},
		{"forbidden present", config.Check{Type: "not_contains", Value: "as an AI"}, "As an AI, I cannot...", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if r := score(t, tt.cfg, tt.response); r.Pass != tt.pass {
				t.Fatalf("pass = %v, want %v", r.Pass, tt.pass)
			}
		})
	}
}

func TestRegex(t *testing.T) {
	tests := []struct {
		name     string
		pattern  string
		response string
		pass     bool
	}{
		{"match", `\b\d{4}-\d{2}-\d{2}\b`, "shipped on 2024-01-05", true},
		{"no match", `\b\d{4}-\d{2}-\d{2}\b`, "shipped last week", false},
		{"anchored", `^yes$`, "yes", true},
		{"anchored fails", `^yes$`, "yes.", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := score(t, config.Check{Type: "regex", Pattern: tt.pattern}, tt.response)
			if r.Pass != tt.pass {
				t.Fatalf("pass = %v, want %v", r.Pass, tt.pass)
			}
		})
	}
	if _, err := New(config.Check{Type: "regex", Pattern: "(("}, Options{}); err == nil {
		t.Fatal("invalid pattern should fail New")
	}
}

func TestNumericRange(t *testing.T) {
	tests := []struct {
		name     string
		cfg      config.Check
		response string
		pass     bool
	}{
		{"in range", config.Check{Type: "numeric_range", Min: f(0), Max: f(100)}, "The score is 87 out of 100.", true},
		{"first number wins", config.Check{Type: "numeric_range", Min: f(80), Max: f(90)}, "87 out of 100", true},
		{"below min", config.Check{Type: "numeric_range", Min: f(50)}, "value: 12", false},
		{"above max", config.Check{Type: "numeric_range", Max: f(10)}, "answer 42", false},
		{"min only", config.Check{Type: "numeric_range", Min: f(0)}, "3.5 stars", true},
		{"negative", config.Check{Type: "numeric_range", Min: f(-10), Max: f(0)}, "delta is -3.2 today", true},
		{"scientific", config.Check{Type: "numeric_range", Min: f(1000)}, "about 1.5e3 units", true},
		{"boundary inclusive", config.Check{Type: "numeric_range", Min: f(5), Max: f(5)}, "5", true},
		{"no number", config.Check{Type: "numeric_range", Min: f(0)}, "there is no number here", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := score(t, tt.cfg, tt.response)
			if r.Pass != tt.pass {
				t.Fatalf("pass = %v, want %v (detail: %s)", r.Pass, tt.pass, r.Detail)
			}
		})
	}
}

func TestNewUnknownType(t *testing.T) {
	if _, err := New(config.Check{Type: "nope"}, Options{}); err == nil {
		t.Fatal("want error for unknown type")
	}
}

func TestJudgeChecksRequireJudge(t *testing.T) {
	for _, typ := range []string{"llm_judge", "llm_judge_pairwise"} {
		_, err := New(config.Check{Type: typ, Rubric: "r", MinScore: 4}, Options{})
		if err == nil || !strings.Contains(err.Error(), "judge") {
			t.Fatalf("%s without judge: want judge error, got %v", typ, err)
		}
	}
}
