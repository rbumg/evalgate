// Package llm is a minimal client for OpenAI-compatible chat completion
// endpoints, with retries and backoff on rate limits and server errors.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strings"
	"time"

	"github.com/rbumg/evalgate/internal/config"
)

// Chatter is the one operation evalgate needs from a model endpoint.
type Chatter interface {
	Chat(ctx context.Context, messages []config.Message) (string, error)
}

// Client talks to one OpenAI-compatible endpoint with one model.
type Client struct {
	BaseURL     string // e.g. https://api.openai.com/v1
	APIKey      string
	Model       string
	Temperature float64
	Seed        *int64 // omitted from requests when nil
	MaxRetries  int    // retries after the first attempt
	RetryBase   time.Duration
	HTTPClient  *http.Client
}

type chatRequest struct {
	Model       string           `json:"model"`
	Messages    []config.Message `json:"messages"`
	Temperature float64          `json:"temperature"`
	Seed        *int64           `json:"seed,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Chat sends one chat completion request and returns the first choice's
// content. 429 and 5xx responses and transport errors are retried with
// exponential backoff and jitter, up to MaxRetries retries.
func (c *Client) Chat(ctx context.Context, messages []config.Message) (string, error) {
	base := c.RetryBase
	if base <= 0 {
		base = 500 * time.Millisecond
	}
	var lastErr error
	for attempt := 0; attempt <= c.MaxRetries; attempt++ {
		if attempt > 0 {
			delay := base << (attempt - 1)
			if delay > 8*time.Second {
				delay = 8 * time.Second
			}
			// Full jitter in [delay/2, delay].
			delay = delay/2 + time.Duration(rand.Int63n(int64(delay/2)+1))
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(delay):
			}
		}
		out, retryable, err := c.do(ctx, messages)
		if err == nil {
			return out, nil
		}
		lastErr = err
		if !retryable {
			return "", err
		}
	}
	return "", fmt.Errorf("giving up after %d attempts: %w", c.MaxRetries+1, lastErr)
}

func (c *Client) do(ctx context.Context, messages []config.Message) (out string, retryable bool, err error) {
	body, err := json.Marshal(chatRequest{
		Model:       c.Model,
		Messages:    messages,
		Temperature: c.Temperature,
		Seed:        c.Seed,
	})
	if err != nil {
		return "", false, err
	}
	url := strings.TrimRight(c.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}

	hc := c.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		// Transport errors are retryable unless the context is done.
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		return "", true, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return "", true, err
	}

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return "", true, fmt.Errorf("%s: HTTP %d: %s", url, resp.StatusCode, snippet(data))
	}
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("%s: HTTP %d: %s", url, resp.StatusCode, snippet(data))
	}

	var cr chatResponse
	if err := json.Unmarshal(data, &cr); err != nil {
		return "", false, fmt.Errorf("decoding response: %w", err)
	}
	if cr.Error != nil {
		return "", false, fmt.Errorf("API error: %s", cr.Error.Message)
	}
	if len(cr.Choices) == 0 {
		return "", false, fmt.Errorf("response has no choices")
	}
	return cr.Choices[0].Message.Content, false, nil
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}
