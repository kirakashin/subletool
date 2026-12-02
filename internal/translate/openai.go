package translate

import (
	"bytes"
	"context"
	"encoding/json"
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

var httpClient = &http.Client{Timeout: 120 * time.Second}

type apiRequest struct {
	Model       string    `json:"model"`
	Messages    []message `json:"messages"`
	Temperature *float64  `json:"temperature,omitempty"`
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type apiResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// rateLimitErr is returned on HTTP 429; wait comes from Retry-After (default 60s).
type rateLimitErr struct{ wait time.Duration }

func (e *rateLimitErr) Error() string { return fmt.Sprintf("rate limited — retry after %v", e.wait) }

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
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		wait := 60 * time.Second
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			if secs, e := strconv.Atoi(strings.TrimSpace(ra)); e == nil && secs > 0 {
				wait = time.Duration(secs) * time.Second
			}
		}
		return "", &rateLimitErr{wait: wait}
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	var apiResp apiResponse
	if err := json.Unmarshal(raw, &apiResp); err != nil {
		return "", fmt.Errorf("parse response: %w", err)
	}
	if apiResp.Error != nil {
		return "", fmt.Errorf("API error: %s", apiResp.Error.Message)
	}
	if len(apiResp.Choices) == 0 {
		return "", fmt.Errorf("empty choices in response")
	}
	return normalizeModelText(apiResp.Choices[0].Message.Content), nil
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
