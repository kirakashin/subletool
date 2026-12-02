package translate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestChatModels(t *testing.T) {
	in := []Model{
		{"gpt-5.6-luna", 300}, {"gpt-6-luna", 500}, {"gpt-6.2-astra", 700}, {"o3", 200},
		{"gpt-realtime-2.1", 800}, {"gpt-image-2.5-flare", 800}, {"text-embedding-3-large", 100},
		{"omni-moderation-latest", 100}, {"gpt-4o-mini-tts", 400}, {"whisper-1", 50}, {"dall-e-3", 50},
		{"gpt-4o", 100}, {"babbage-002", 10},
		{"gpt-6.2-sol-healthcare", 900}, {"gpt-5.5-2026-04-23", 900}, {"gpt-6-cyber", 900},
	}
	var ids []string
	for _, m := range ChatModels(in) {
		ids = append(ids, m.ID)
	}
	want := []string{"gpt-6.2-astra", "gpt-6-luna", "gpt-5.6-luna", "o3", "gpt-4o"}
	if !reflect.DeepEqual(ids, want) {
		t.Errorf("ChatModels = %v, want %v", ids, want)
	}
}

func TestListModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":{"message":"Incorrect API key","code":"invalid_api_key"}}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []Model{{"gpt-6-luna", 2}, {"gpt-image-2", 3}, {"gpt-5.6-luna", 1}}})
	}))
	defer srv.Close()
	old := modelsURL
	modelsURL = srv.URL
	defer func() { modelsURL = old }()

	got, err := ListModels(context.Background(), "good")
	if err != nil || len(got) != 2 || got[0].ID != "gpt-6-luna" {
		t.Errorf("ListModels = %v, %v", got, err)
	}
	if _, err := ListModels(context.Background(), "bad"); err == nil {
		t.Error("bad key: expected an error")
	}
}
