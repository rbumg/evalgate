package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSuite(t *testing.T, name, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const validSuite = `
suite: extraction
description: structured extraction
cases:
  - id: date
    required: true
    input:
      prompt: "Extract the date: order placed 2024-01-05"
    checks:
      - type: contains
        value: "2024-01-05"
  - id: chat
    input:
      messages:
        - role: system
          content: You answer tersely.
        - role: user
          content: What is 2+2?
    checks:
      - type: regex
        pattern: "\\b4\\b"
      - type: numeric_range
        min: 4
        max: 4
`

func TestLoadValidSuite(t *testing.T) {
	path := writeSuite(t, "s.yaml", validSuite)
	s, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "extraction" || len(s.Cases) != 2 {
		t.Fatalf("got suite %q with %d cases", s.Name, len(s.Cases))
	}
	if !s.Cases[0].Required || s.Cases[1].Required {
		t.Fatalf("required flags wrong: %+v", s.Cases)
	}
	msgs := s.Cases[0].Input.ToMessages()
	if len(msgs) != 1 || msgs[0].Role != "user" {
		t.Fatalf("prompt should become one user message, got %+v", msgs)
	}
	if got := len(s.Cases[1].Input.ToMessages()); got != 2 {
		t.Fatalf("messages input should pass through, got %d messages", got)
	}
}

func TestLoadDirectory(t *testing.T) {
	dir := t.TempDir()
	for i, name := range []string{"a.yaml", "b.yml"} {
		content := strings.Replace(validSuite, "suite: extraction", "suite: s"+string(rune('a'+i)), 1)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	suites, err := Load([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(suites) != 2 {
		t.Fatalf("want 2 suites, got %d", len(suites))
	}
}

func TestValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "missing suite name",
			yaml:    "cases:\n  - id: x\n    input: {prompt: hi}\n    checks: [{type: exact, value: y}]\n",
			wantErr: "suite name is required",
		},
		{
			name:    "no cases",
			yaml:    "suite: s\ncases: []\n",
			wantErr: "has no cases",
		},
		{
			name:    "missing id",
			yaml:    "suite: s\ncases:\n  - input: {prompt: hi}\n    checks: [{type: exact, value: y}]\n",
			wantErr: "has no id",
		},
		{
			name: "duplicate id",
			yaml: "suite: s\ncases:\n" +
				"  - {id: x, input: {prompt: hi}, checks: [{type: exact, value: y}]}\n" +
				"  - {id: x, input: {prompt: hi}, checks: [{type: exact, value: y}]}\n",
			wantErr: "duplicate case id",
		},
		{
			name:    "no input",
			yaml:    "suite: s\ncases:\n  - {id: x, checks: [{type: exact, value: y}]}\n",
			wantErr: "exactly one of prompt or messages",
		},
		{
			name: "both inputs",
			yaml: "suite: s\ncases:\n  - id: x\n    input:\n      prompt: hi\n      messages: [{role: user, content: hi}]\n" +
				"    checks: [{type: exact, value: y}]\n",
			wantErr: "exactly one of prompt or messages",
		},
		{
			name:    "no checks",
			yaml:    "suite: s\ncases:\n  - {id: x, input: {prompt: hi}, checks: []}\n",
			wantErr: "at least one check",
		},
		{
			name:    "unknown check type",
			yaml:    "suite: s\ncases:\n  - {id: x, input: {prompt: hi}, checks: [{type: fuzzy}]}\n",
			wantErr: "unknown check type",
		},
		{
			name:    "bad regex",
			yaml:    "suite: s\ncases:\n  - {id: x, input: {prompt: hi}, checks: [{type: regex, pattern: '(('}]}\n",
			wantErr: "invalid pattern",
		},
		{
			name:    "numeric range needs bounds",
			yaml:    "suite: s\ncases:\n  - {id: x, input: {prompt: hi}, checks: [{type: numeric_range}]}\n",
			wantErr: "min and/or max",
		},
		{
			name:    "numeric range inverted",
			yaml:    "suite: s\ncases:\n  - {id: x, input: {prompt: hi}, checks: [{type: numeric_range, min: 5, max: 1}]}\n",
			wantErr: "min 5 > max 1",
		},
		{
			name:    "judge needs rubric",
			yaml:    "suite: s\ncases:\n  - {id: x, input: {prompt: hi}, checks: [{type: llm_judge}]}\n",
			wantErr: "requires rubric",
		},
		{
			name:    "judge min_score bounds",
			yaml:    "suite: s\ncases:\n  - {id: x, input: {prompt: hi}, checks: [{type: llm_judge, rubric: r, min_score: 6}]}\n",
			wantErr: "min_score must be in 1..5",
		},
		{
			name:    "unknown yaml field",
			yaml:    "suite: s\nbogus: true\ncases:\n  - {id: x, input: {prompt: hi}, checks: [{type: exact, value: y}]}\n",
			wantErr: "bogus",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeSuite(t, "s.yaml", tt.yaml)
			_, err := LoadFile(path)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error %q does not contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestJudgeMinScoreDefault(t *testing.T) {
	path := writeSuite(t, "s.yaml",
		"suite: s\ncases:\n  - {id: x, input: {prompt: hi}, checks: [{type: llm_judge, rubric: r}]}\n")
	s, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Cases[0].Checks[0].MinScore; got != 4 {
		t.Fatalf("default min_score = %d, want 4", got)
	}
}

func TestDuplicateSuiteNames(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.yaml", "b.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(validSuite), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Load([]string{dir})
	if err == nil || !strings.Contains(err.Error(), "duplicate suite name") {
		t.Fatalf("want duplicate suite name error, got %v", err)
	}
}

func TestInputText(t *testing.T) {
	in := Input{Messages: []Message{{Role: "system", Content: "a"}, {Role: "user", Content: "b"}}}
	want := "system: a\nuser: b"
	if got := in.Text(); got != want {
		t.Fatalf("Text() = %q, want %q", got, want)
	}
	if got := (Input{Prompt: "p"}).Text(); got != "p" {
		t.Fatalf("Text() = %q, want p", got)
	}
}
