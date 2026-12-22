package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		latest, current string
		want            bool
	}{
		{"0.4.0", "0.3.0", true}, {"0.10.0", "0.9.9", true}, {"1.0.0", "0.9.0", true},
		{"0.3.0", "0.3.0", false}, {"0.3.0", "0.4.0", false},
		{"0.3.0", "0.3.0-SNAPSHOT-abc", true}, {"0.2.0", "0.3.0-SNAPSHOT-abc", false},
		{"0.4.0", "dev", false}, {"junk", "0.3.0", false}, {"0.4", "0.3.0", false},
	} {
		if got := Newer(c.latest, c.current); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.latest, c.current, got)
		}
	}
}

// latestPage is where the fake releases/latest redirects to.
var latestPage string

// fakeGitHub serves one release 9.9.9 whose zip holds exe; sum overrides the checksum.
func fakeGitHub(t *testing.T, exe []byte, sum string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("subletool.exe")
	w.Write(exe)
	zw.Close()
	name := "subletool_9.9.9_windows_amd64.zip"
	if sum == "" {
		sum = fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	mux.HandleFunc("/api", func(w http.ResponseWriter, _ *http.Request) {
		dl := srv.URL + "/releases/download/v9.9.9/"
		fmt.Fprintf(w, `{"tag_name":"v9.9.9","assets":[{"name":%q,"browser_download_url":%q},
			{"name":"checksums.txt","browser_download_url":%q},
			{"name":"evil","browser_download_url":"https://example.com/evil"}]}`, name, dl+name, dl+"checksums.txt")
	})
	latestPage = srv.URL + "/releases/tag/v9.9.9"
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, latestPage, http.StatusFound)
	})
	mux.HandleFunc("/releases/download/v9.9.9/checksums.txt", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "%s  other.zip\n%s  %s\n", strings.Repeat("0", 64), sum, name)
	})
	mux.HandleFunc("/releases/download/v9.9.9/"+name, func(w http.ResponseWriter, _ *http.Request) { w.Write(buf.Bytes()) })
	oldAPI, oldSite := apiURL, siteURL
	apiURL, siteURL = srv.URL+"/api", srv.URL+"/releases/"
	t.Cleanup(func() { srv.Close(); apiURL, siteURL = oldAPI, oldSite })
}

func TestDownload(t *testing.T) {
	ctx := context.Background()
	fakeGitHub(t, []byte("MZ new"), "")
	r, err := Latest(ctx, "0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != "9.9.9" || len(r.Assets) != 2 {
		t.Errorf("release = %+v, want 9.9.9 with 2 assets (foreign URL dropped)", r)
	}
	if got, err := Download(ctx, r, "amd64", "0.1.0"); err != nil || string(got) != "MZ new" {
		t.Errorf("Download = %q, %v", got, err)
	}
	if _, err := Download(ctx, r, "arm64", "0.1.0"); err == nil {
		t.Error("missing architecture: want an error")
	}
}

// The API is out of requests: the version comes from the releases/latest redirect.
func TestLatestWithoutAPI(t *testing.T) {
	ctx := context.Background()
	fakeGitHub(t, []byte("MZ new"), "")
	apiURL = siteURL + "no-such-api"
	r, err := Latest(ctx, "0.1.0")
	if err != nil || r.Version != "9.9.9" {
		t.Fatalf("Latest = %+v, %v", r, err)
	}
	if got, err := Download(ctx, r, "amd64", "0.1.0"); err != nil || string(got) != "MZ new" {
		t.Errorf("Download = %q, %v", got, err)
	}
	latestPage = "https://example.com/releases/tag/v9.9.9"
	if r, err := Latest(ctx, "0.1.0"); err == nil {
		t.Errorf("foreign redirect accepted: %+v", r)
	}
}

func TestDownloadRejects(t *testing.T) {
	for name, c := range map[string]struct{ exe, sum, want string }{
		"bad checksum":  {"MZ new", strings.Repeat("a", 64), "контрольная сумма"},
		"not a program": {"<html>", "", "не программа"},
	} {
		t.Run(name, func(t *testing.T) {
			fakeGitHub(t, []byte(c.exe), c.sum)
			r, err := Latest(context.Background(), "0.1.0")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Download(context.Background(), r, "amd64", "0.1.0"); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}

func TestReplace(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "subletool.exe")
	os.WriteFile(exe, []byte("old"), 0o755)
	os.WriteFile(exe+".old", []byte("older"), 0o755) // left from the previous update
	if !Writable(exe) {
		t.Error("temp dir must be writable")
	}
	if err := Replace(exe, []byte("new")); err != nil {
		t.Fatal(err)
	}
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	if read(exe) != "new" || read(exe+".old") != "old" {
		t.Errorf("exe = %q, old = %q", read(exe), read(exe+".old"))
	}
	if !CleanUp(exe) || !CleanUp(exe) {
		t.Error("CleanUp must succeed, also when there is nothing to remove")
	}
	if left, _ := os.ReadDir(filepath.Dir(exe)); len(left) != 1 {
		t.Errorf("files left: %v", left)
	}
}
