package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// end-to-end: mock endpoint -> update baseline -> gate passes -> model
// regresses -> gate fails with exit 1 -> unreachable endpoint -> exit 2.
func TestEndToEnd(t *testing.T) {
	var mu sync.Mutex
	reply := "The refund window is 30 days."
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		content := reply
		mu.Unlock()
		out := map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": content}}}}
		json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()

	dir := t.TempDir()
	suitePath := filepath.Join(dir, "suite.yaml")
	suite := `suite: support
cases:
  - id: refund-window
    required: true
    input:
      prompt: How long is the refund window?
    checks:
      - type: contains
        value: "30 days"
      - type: numeric_range
        min: 30
        max: 30
`
	if err := os.WriteFile(suitePath, []byte(suite), 0o644); err != nil {
		t.Fatal(err)
	}
	baselinePath := filepath.Join(dir, "baseline.json")

	base := []string{"run", "--endpoint", srv.URL, "--model", "m", "--baseline", baselinePath}

	// 1. Write the baseline.
	if code := realMain(append(base, "--update-baseline", suitePath)); code != 0 {
		t.Fatalf("update-baseline exit = %d", code)
	}
	if _, err := os.Stat(baselinePath); err != nil {
		t.Fatalf("baseline not written: %v", err)
	}

	// 2. Same behavior gates green, and markdown lands in --output.
	reportPath := filepath.Join(dir, "report.md")
	if code := realMain(append(base, "--format", "markdown", "--output", reportPath, suitePath)); code != 0 {
		t.Fatalf("gate exit = %d, want 0", code)
	}
	md, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(md), "## evalgate: PASS") {
		t.Fatalf("markdown report:\n%s", md)
	}

	// 3. Model regresses: required case fails -> exit 1.
	mu.Lock()
	reply = "Please contact support."
	mu.Unlock()
	if code := realMain(append(base, "--format", "json", "--output", filepath.Join(dir, "r.json"), suitePath)); code != 1 {
		t.Fatalf("regressed gate exit = %d, want 1", code)
	}

	// 4. Unreachable endpoint -> exit 2.
	args := []string{"run", "--endpoint", "http://127.0.0.1:1", "--model", "m",
		"--baseline", baselinePath, "--max-retries", "0", suitePath}
	if code := realMain(args); code != 2 {
		t.Fatalf("infra failure exit = %d, want 2", code)
	}
}

func TestValidateCommand(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "s.yaml")
	os.WriteFile(good, []byte("suite: s\ncases:\n  - {id: x, input: {prompt: hi}, checks: [{type: exact, value: y}]}\n"), 0o644)
	if code := realMain([]string{"validate", good}); code != 0 {
		t.Fatalf("validate exit = %d", code)
	}
	bad := filepath.Join(dir, "bad.yaml")
	os.WriteFile(bad, []byte("suite: s\ncases: []\n"), 0o644)
	if code := realMain([]string{"validate", bad}); code != 2 {
		t.Fatalf("validate bad exit = %d, want 2", code)
	}
}

func TestUsageErrors(t *testing.T) {
	if code := realMain(nil); code != 2 {
		t.Fatalf("no args exit = %d, want 2", code)
	}
	if code := realMain([]string{"bogus"}); code != 2 {
		t.Fatalf("unknown command exit = %d, want 2", code)
	}
	if code := realMain([]string{"run"}); code != 2 {
		t.Fatalf("run without --model exit = %d, want 2", code)
	}
	if code := realMain([]string{"version"}); code != 0 {
		t.Fatalf("version exit = %d", code)
	}
}
