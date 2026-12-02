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
	Model       string    `json:"model"`
	Messages    []message `json:"messages"`
	Temperature *float64  `json:"temperature,omitempty"`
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
	Error *apiErrorBody `json:"error"`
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

func systemPrompt(lang string) string {
	return fmt.Sprintf(
		"You are a subtitle translator.\n"+
			"Translate subtitles to natural %s.\n"+
			"Keep subtitle numbers unchanged.\n"+
			"Keep timestamps unchanged.\n"+
			"Translate only subtitle text.\n"+
			"Preserve line breaks inside each subtitle block when possible.\n"+
			"Do not add comments, explanations, markdown, or code fences.\n"+
			"Do not omit jokes, slang, profanity, or interjections.\n"+
			"Output valid SRT only.",
		lang,
	)
}

// callOpenAI sends one SRT chunk for translation and returns the model's SRT text.
// Failures are *APIError (HTTP errors), errBadOutput (unusable answer) or transport errors.
func callOpenAI(ctx context.Context, rl *RateLimiter, opts Options, chunkText string) (string, error) {
	if err := rl.Acquire(ctx); err != nil {
		return "", err
	}
	body, err := json.Marshal(apiRequest{
		Model: opts.Model,
		Messages: []message{
			{Role: "developer", Content: systemPrompt(opts.Lang)},
			{Role: "user", Content: chunkText},
		},
		Temperature: opts.Temperature,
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
	reFenceStart = regexp.MustCompile("(?s)^```(?:srt|text)?\\s*")
	reFenceEnd   = regexp.MustCompile("(?s)\\s*```\\s*$")
)

// normalizeModelText strips surrounding whitespace and markdown code fences.
func normalizeModelText(s string) string {
	s = strings.TrimSpace(s)
	s = reFenceStart.ReplaceAllString(s, "")
	s = reFenceEnd.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}
