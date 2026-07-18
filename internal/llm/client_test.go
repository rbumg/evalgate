package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rbumg/evalgate/internal/config"
)

func chatOK(content string) string {
	resp := map[string]any{
		"choices": []any{
			map[string]any{"message": map[string]any{"content": content}},
		},
	}
	b, _ := json.Marshal(resp)
	return string(b)
}

func newClient(url string) *Client {
	return &Client{
		BaseURL:    url,
		APIKey:     "test-key",
		Model:      "test-model",
		MaxRetries: 3,
		RetryBase:  time.Millisecond,
	}
}

func TestChatSuccessAndRequestShape(t *testing.T) {
	seed := int64(42)
	var got chatRequest
	var auth, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		auth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Write([]byte(chatOK("hi there")))
	}))
	defer srv.Close()

	c := newClient(srv.URL + "/v1")
	c.Temperature = 0
	c.Seed = &seed
	out, err := c.Chat(context.Background(), []config.Message{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if out != "hi there" {
		t.Fatalf("content = %q", out)
	}
	if path != "/v1/chat/completions" {
		t.Fatalf("path = %q", path)
	}
	if auth != "Bearer test-key" {
		t.Fatalf("auth = %q", auth)
	}
	if got.Model != "test-model" || got.Temperature != 0 {
		t.Fatalf("request = %+v", got)
	}
	if got.Seed == nil || *got.Seed != 42 {
		t.Fatalf("seed not passed through: %+v", got.Seed)
	}
}

func TestSeedOmittedWhenNil(t *testing.T) {
	var raw map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&raw)
		w.Write([]byte(chatOK("x")))
	}))
	defer srv.Close()

	c := newClient(srv.URL)
	if _, err := c.Chat(context.Background(), []config.Message{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}
	if _, present := raw["seed"]; present {
		t.Fatal("seed should be omitted when unset")
	}
	if _, present := raw["temperature"]; !present {
		t.Fatal("temperature should always be sent")
	}
}

func TestRetryOn429ThenSuccess(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(chatOK("finally")))
	}))
	defer srv.Close()

	out, err := newClient(srv.URL).Chat(context.Background(), []config.Message{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if out != "finally" || calls.Load() != 3 {
		t.Fatalf("out=%q calls=%d", out, calls.Load())
	}
}

func TestRetryOn500ThenSuccess(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(chatOK("ok")))
	}))
	defer srv.Close()

	if _, err := newClient(srv.URL).Chat(context.Background(), []config.Message{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

func TestGivesUpAfterMaxRetries(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := newClient(srv.URL)
	c.MaxRetries = 2
	_, err := c.Chat(context.Background(), []config.Message{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("want error")
	}
	if calls.Load() != 3 { // 1 attempt + 2 retries
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
	if !strings.Contains(err.Error(), "giving up after 3 attempts") {
		t.Fatalf("err = %v", err)
	}
}

func TestNoRetryOn4xx(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error": {"message": "bad request"}}`))
	}))
	defer srv.Close()

	_, err := newClient(srv.URL).Chat(context.Background(), []config.Message{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("want error")
	}
	if calls.Load() != 1 {
		t.Fatalf("400 must not be retried, got %d calls", calls.Load())
	}
}

func TestContextCancellationStopsRetries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := newClient(srv.URL)
	c.MaxRetries = 100
	c.RetryBase = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.Chat(ctx, []config.Message{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("want error")
	}
}

func TestEmptyChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"choices": []}`))
	}))
	defer srv.Close()

	_, err := newClient(srv.URL).Chat(context.Background(), []config.Message{{Role: "user", Content: "hi"}})
	if err == nil || !strings.Contains(err.Error(), "no choices") {
		t.Fatalf("err = %v", err)
	}
}
