package translate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

// modelsURL is a variable so tests can point it at a fake server.
var modelsURL = "https://api.openai.com/v1/models"

// FallbackModels is shown when the account's model list can't be fetched
// (no key, offline). Newest first; checked against OpenAI's docs in Dec 2026.
var FallbackModels = []string{
	"gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-terra", "gpt-6-luna",
	"gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "gpt-5.5",
}

// Model is one entry of the account's model list.
type Model struct {
	ID      string `json:"id"`
	Created int64  `json:"created"`
}

var (
	reChatModel = regexp.MustCompile(`^(gpt-\d|o\d)`)
	// Not usable for text chat completions (media, embeddings, moderation, specialised endpoints)
	// or not useful in the picker (domain variants like -healthcare/-cyber).
	reNotChat = regexp.MustCompile(`audio|realtime|image|tts|transcribe|whisper|dall-e|embedding|moderation|search|live|codex|computer-use|instruct|healthcare|cyber`)
	// Dated snapshots (gpt-5.5-2026-04-23) duplicate their undated alias.
	reSnapshot = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)
)

// ChatModels keeps the models that can translate text via chat completions,
// newest first (by creation time, then by name).
func ChatModels(all []Model) []Model {
	var out []Model
	for _, m := range all {
		id := strings.ToLower(m.ID)
		if reChatModel.MatchString(id) && !reNotChat.MatchString(id) && !reSnapshot.MatchString(id) {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created > out[j].Created
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// ListModels returns the chat models available to apiKey's account, newest first.
func ListModels(ctx context.Context, apiKey string) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, newAPIError(resp.StatusCode, resp.Header, raw)
	}
	var body struct {
		Data []Model `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, fmt.Errorf("parse model list: %w", err)
	}
	return ChatModels(body.Data), nil
}
