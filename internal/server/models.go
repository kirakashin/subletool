package server

import (
	"net/http"
	"sync"
	"time"

	"github.com/kirakashin/subletool/internal/apikey"
	"github.com/kirakashin/subletool/internal/translate"
)

// The model list is fetched from the user's OpenAI account (only models they can use),
// cached for a few minutes, and replaced by a built-in list when that is impossible.

var modelCache struct {
	sync.Mutex
	key  string
	at   time.Time
	list []string
}

const modelCacheTTL = 10 * time.Minute

// GET /api/models[?refresh=1] → {"models": [...], "source": "account|fallback", "error"?}
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	key := apikey.Load()
	if key == "" {
		writeJSON(w, map[string]any{"models": translate.FallbackModels, "source": "fallback", "error": "нет ключа OpenAI"})
		return
	}
	modelCache.Lock()
	cached := modelCache.key == key && time.Since(modelCache.at) < modelCacheTTL && r.URL.Query().Get("refresh") == ""
	list := modelCache.list
	modelCache.Unlock()
	if cached {
		writeJSON(w, map[string]any{"models": list, "source": "account"})
		return
	}

	models, err := translate.ListModels(r.Context(), key)
	if err != nil || len(models) == 0 {
		msg := "список моделей пуст"
		if err != nil {
			msg = err.Error()
		}
		writeJSON(w, map[string]any{"models": translate.FallbackModels, "source": "fallback", "error": msg})
		return
	}
	list = make([]string, len(models))
	for i, m := range models {
		list[i] = m.ID
	}
	modelCache.Lock()
	modelCache.key, modelCache.at, modelCache.list = key, time.Now(), list
	modelCache.Unlock()
	writeJSON(w, map[string]any{"models": list, "source": "account"})
}
