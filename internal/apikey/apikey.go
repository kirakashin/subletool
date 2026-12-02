// Package apikey loads and stores the OpenAI API key.
// Priority: OPENAI_API_KEY env var → ~/.openai_key (UTF-8, BOM tolerated, first non-empty line).
package apikey

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const envVar = "OPENAI_API_KEY"

func filePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".openai_key"), nil
}

func fromFile() string {
	p, err := filePath()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	// First non-empty line: the file may hold a trailing newline or notes after the key.
	for _, line := range strings.Split(strings.TrimPrefix(string(data), "\xEF\xBB\xBF"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// Load returns the key, or "" if none is configured.
func Load() string {
	key, _ := Lookup()
	return key
}

// Lookup returns the key and where it came from: "env", "file" or "none".
func Lookup() (key, source string) {
	if v := strings.TrimSpace(os.Getenv(envVar)); v != "" {
		return v, "env"
	}
	if v := fromFile(); v != "" {
		return v, "file"
	}
	return "", "none"
}

// Save writes key to ~/.openai_key (UTF-8 with BOM, mode 0600).
func Save(key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("key cannot be empty")
	}
	p, err := filePath()
	if err != nil {
		return err
	}
	return os.WriteFile(p, append([]byte("\xEF\xBB\xBF"), key...), 0600)
}

// Mask shows only the first and last 4 characters.
func Mask(k string) string {
	if len(k) <= 8 {
		return "****"
	}
	return k[:4] + "****" + k[len(k)-4:]
}
