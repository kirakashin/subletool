package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateShortcut(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "sub dir", "subletool.exe") // spaces in the path must survive
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, []byte("x"), 0o644)
	lnk, err := createShortcut("'"+dir+"'", exe)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(lnk) != "SubLETool.lnk" {
		t.Fatalf("lnk = %q", lnk)
	}
	cmd := exec.Command("powershell", "-NoProfile", "-Command", "(New-Object -ComObject WScript.Shell).CreateShortcut($env:L).TargetPath")
	cmd.Env = append(os.Environ(), "L="+lnk)
	got, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	a, errA := os.Stat(strings.TrimSpace(string(got))) // 8.3 vs long names: compare files, not strings
	b, _ := os.Stat(exe)
	if errA != nil || !os.SameFile(a, b) {
		t.Errorf("target = %q, want %q", got, exe)
	}
	if _, err := CreateShortcut("nowhere"); err == nil {
		t.Error("unknown location accepted")
	}
}
