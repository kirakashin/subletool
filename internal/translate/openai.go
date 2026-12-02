package translate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// apiURL is a variable so tests can point it at a fake server.
var apiURL = "https://api.openai.com/v1/chat/completions"

var httpClient = &http.Client{Timeout: 5 * time.Minute}

// ErrFatal matches (errors.Is) API errors that retrying cannot fix: a bad key, a bad
// request, an unknown model or an exhausted quota. The caller should stop the whole job.
var ErrFatal = errors.New("fatal API error")

// errBadOutput marks a response that arrived fine but is unusable (broken SRT, truncated,
// refused). Halving the batch may help, unlike with transport or server errors.
var errBadOutput = errors.New("unusable model output")

// APIError is a non-success answer from the API.
type APIError struct {
	Status     int    // HTTP status
	Code       string // OpenAI error code or type, e.g. "insufficient_quota"
	Message    string
	Retryable  bool          // 5xx, 408, 409 and ordinary 429
	RetryAfter time.Duration // from the Retry-After header, 0 if absent
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("API error HTTP %d", e.Status)
	if e.Code != "" {
		s += " (" + e.Code + ")"
	}
	return s + ": " + e.Message
}

// Fatal reports whether retrying is pointless.
func (e *APIError) Fatal() bool {
	switch e.Status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return true
	}
	return e.Status == http.StatusTooManyRequests && !e.Retryable
}

// RateLimited reports an ordinary (non-quota) 429.
func (e *APIError) RateLimited() bool { return e.Status == http.StatusTooManyRequests && e.Retryable }

// Is makes errors.Is(err, ErrFatal) true for fatal API errors.
func (e *APIError) Is(target error) bool { return target == ErrFatal && e.Fatal() }

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type apiRequest struct {
	Model           string    `json:"model"`
	Messages        []message `json:"messages"`
	Temperature     *float64  `json:"temperature,omitempty"`
	ReasoningEffort string    `json:"reasoning_effort,omitempty"`
	ResponseFormat  any       `json:"response_format,omitempty"`
}

// chatRequest is what a caller wants; callOpenAI adds model, temperature and reasoning effort.
type chatRequest struct {
	Messages []message
	Format   any  // response_format (strict JSON schema)
	Glossary bool // glossary pass: allow a little more reasoning
}

type apiErrorBody struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

type apiResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
			Refusal string `json:"refusal"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		PromptDetails    struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		CompletionDetails struct {
			ReasoningTokens int64 `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	} `json:"usage"`
	Error *apiErrorBody `json:"error"`
}

// Stats accumulates API usage over a job; safe for concurrent use. A nil *Stats ignores updates.
type Stats struct {
	Requests, Prompt, Cached, Completion, Reasoning atomic.Int64
}

func (s *Stats) add(r *apiResponse) {
	if s == nil {
		return
	}
	s.Requests.Add(1)
	if u := r.Usage; u != nil {
		s.Prompt.Add(u.PromptTokens)
		s.Cached.Add(u.PromptDetails.CachedTokens)
		s.Completion.Add(u.CompletionTokens)
		s.Reasoning.Add(u.CompletionDetails.ReasoningTokens)
	}
}

func (s *Stats) String() string {
	return fmt.Sprintf("%d requests · input %d tokens (cached %d) · output %d tokens (reasoning %d)",
		s.Requests.Load(), s.Prompt.Load(), s.Cached.Load(), s.Completion.Load(), s.Reasoning.Load())
}

func (b *apiErrorBody) code() string {
	if c, ok := b.Code.(string); ok && c != "" {
		return c
	}
	return b.Type
}

// newAPIError builds an APIError from a non-200 response.
func newAPIError(status int, header http.Header, body []byte) *APIError {
	e := &APIError{Status: status, Message: strings.TrimSpace(string(body))}
	var parsed apiResponse
	if json.Unmarshal(body, &parsed) == nil && parsed.Error != nil {
		e.Message = parsed.Error.Message
		e.Code = parsed.Error.code()
	}
	if len(e.Message) > 300 {
		e.Message = e.Message[:300] + "…"
	}
	if e.Message == "" {
		e.Message = http.StatusText(status)
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(header.Get("Retry-After"))); err == nil && secs > 0 {
		e.RetryAfter = time.Duration(secs) * time.Second
	}
	quota := e.Code == "insufficient_quota"
	e.Retryable = status >= 500 || status == http.StatusRequestTimeout || status == http.StatusConflict ||
		(status == http.StatusTooManyRequests && !quota)
	return e
}

// callOpenAI sends one chat request and returns the model's message content.
// Failures are *APIError (HTTP errors), errBadOutput (unusable answer) or transport errors.
// A reasoning effort the model rejects is stepped down and retried (and remembered).
func callOpenAI(ctx context.Context, rl *RateLimiter, opts Options, cr chatRequest) (string, error) {
	effort := effortFor(opts.Model, cr.Glossary)
	for {
		content, err := callOnce(ctx, rl, opts, cr, effort)
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusBadRequest && strings.Contains(apiErr.Message, "reasoning_effort") {
			if next, ok := stepDown(effort); ok {
				effortOverride.Store(opts.Model, next)
				effort = next
				continue
			}
		}
		return content, err
	}
}

func callOnce(ctx context.Context, rl *RateLimiter, opts Options, cr chatRequest, effort string) (string, error) {
	if err := rl.Acquire(ctx); err != nil {
		return "", err
	}
	body, err := json.Marshal(apiRequest{
		Model:           opts.Model,
		Messages:        cr.Messages,
		Temperature:     opts.Temperature,
		ReasoningEffort: effort,
		ResponseFormat:  cr.Format,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+opts.APIKey)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return "", fmt.Errorf("read response (HTTP %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", newAPIError(resp.StatusCode, resp.Header, raw)
	}

	var apiResp apiResponse
	if err := json.Unmarshal(raw, &apiResp); err != nil {
		return "", fmt.Errorf("parse response (HTTP 200): %w", err)
	}
	opts.Stats.add(&apiResp) // billed even if the answer turns out unusable
	if apiResp.Error != nil {
		return "", &APIError{Status: resp.StatusCode, Code: apiResp.Error.code(), Message: apiResp.Error.Message}
	}
	if len(apiResp.Choices) == 0 {
		return "", fmt.Errorf("empty choices in response (HTTP 200): %w", errBadOutput)
	}
	c := apiResp.Choices[0]
	if c.Message.Refusal != "" {
		return "", fmt.Errorf("model refused: %s: %w", c.Message.Refusal, errBadOutput)
	}
	if c.FinishReason == "length" || c.FinishReason == "content_filter" {
		return "", fmt.Errorf("finish_reason=%s: %w", c.FinishReason, errBadOutput)
	}
	return normalizeModelText(c.Message.Content), nil
}

var (
	reFenceStart = regexp.MustCompile("(?s)^```(?:srt|text|json)?\\s*")
	reFenceEnd   = regexp.MustCompile("(?s)\\s*```\\s*$")
)

// normalizeModelText strips surrounding whitespace and markdown code fences.
func normalizeModelText(s string) string {
	s = strings.TrimSpace(s)
	s = reFenceStart.ReplaceAllString(s, "")
	s = reFenceEnd.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}
