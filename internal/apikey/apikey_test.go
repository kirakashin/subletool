package apikey

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFromFileUsesFirstNonEmptyLine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(envVar, "")
	content := "\xEF\xBB\xBF\r\n  \r\n  sk-first \r\nsk-second\r\n"
	if err := os.WriteFile(filepath.Join(home, ".openai_key"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if key, src := Lookup(); key != "sk-first" || src != "file" {
		t.Errorf("Lookup = %q, %q", key, src)
	}
}
