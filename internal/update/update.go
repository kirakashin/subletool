// Package update checks GitHub Releases for a newer SubLETool and replaces the running
// program with it (Windows: the plain zip from the release, verified against checksums.txt).
package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Variables, not constants, so that a test build can point them at a local server (-ldflags -X).
var (
	apiURL  = "https://api.github.com/repos/kirakashin/subletool/releases/latest"
	siteURL = "https://github.com/kirakashin/subletool/releases/"
)

const (
	exeName      = "subletool.exe"
	checksumFile = "checksums.txt"
	maxDownload  = 200 << 20
)

// Release is the latest published release.
type Release struct {
	Version string            `json:"version"` // "0.4.0", without the "v"
	Assets  map[string]string `json:"-"`       // file name → download URL
}

// PageURL is the release's page on GitHub ("" version: the list's latest entry).
func PageURL(version string) string {
	if _, ok := parse(version); !ok {
		return siteURL + "latest"
	}
	return siteURL + "tag/v" + version
}

// Latest asks GitHub for the latest release (drafts and pre-releases are not returned).
// The API allows 60 anonymous requests an hour per IP, which a shared VPN or office address uses up
// quickly, so when it fails the version is taken from where the releases/latest page redirects to.
func Latest(ctx context.Context, current string) (*Release, error) {
	r, err := latestFromAPI(ctx, current)
	if err == nil {
		return r, nil
	}
	if r, err2 := latestFromPage(ctx, current); err2 == nil {
		return r, nil
	}
	return nil, err
}

func latestFromPage(ctx context.Context, current string) (*Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, siteURL+"latest", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "SubLETool/"+current)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	version, ok := strings.CutPrefix(resp.Header.Get("Location"), siteURL+"tag/v")
	if _, valid := parse(version); !ok || !valid {
		return nil, fmt.Errorf("releases/latest: HTTP %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	r := &Release{Version: version, Assets: map[string]string{}}
	for _, name := range []string{checksumFile, zipName(version, "amd64"), zipName(version, "arm64")} {
		r.Assets[name] = siteURL + "download/v" + version + "/" + name
	}
	return r, nil
}

func zipName(version, arch string) string {
	return fmt.Sprintf("subletool_%s_windows_%s.zip", version, arch)
}

func latestFromAPI(ctx context.Context, current string) (*Release, error) {
	body, err := get(ctx, apiURL, current, 4<<20)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("ответ GitHub не разобран: %w", err)
	}
	r := &Release{Version: strings.TrimPrefix(raw.Tag, "v"), Assets: map[string]string{}}
	if _, ok := parse(r.Version); !ok {
		return nil, fmt.Errorf("непонятная версия релиза %q", raw.Tag)
	}
	for _, a := range raw.Assets {
		if strings.HasPrefix(a.URL, siteURL+"download/") { // never download from anywhere else
			r.Assets[a.Name] = a.URL
		}
	}
	return r, nil
}

type semver struct {
	n   [3]int
	pre bool // "-rc1", "-SNAPSHOT-…": older than the same version without a suffix
}

func parse(v string) (semver, bool) {
	var s semver
	core, _, pre := strings.Cut(v, "-")
	s.pre = pre
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return s, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || strconv.Itoa(n) != p {
			return s, false
		}
		s.n[i] = n
	}
	return s, true
}

// Newer reports whether latest is a later version than current. Development builds
// ("dev") are never offered an update.
func Newer(latest, current string) bool {
	l, ok1 := parse(latest)
	c, ok2 := parse(current)
	if !ok1 || !ok2 {
		return false
	}
	for i := range l.n {
		if l.n[i] != c.n[i] {
			return l.n[i] > c.n[i]
		}
	}
	return c.pre && !l.pre
}

// Writable reports whether the program in exe can be replaced (not so in Program Files).
func Writable(exe string) bool {
	f, err := os.CreateTemp(filepath.Dir(exe), ".subletool-*")
	if err != nil {
		return false
	}
	f.Close()
	return os.Remove(f.Name()) == nil
}

// Download returns the new program for windows/arch after checking the archive's SHA-256.
func Download(ctx context.Context, r *Release, arch, current string) ([]byte, error) {
	name := zipName(r.Version, arch)
	zipURL, sumsURL := r.Assets[name], r.Assets[checksumFile]
	if zipURL == "" || sumsURL == "" {
		return nil, fmt.Errorf("в релизе %s нет файла %s или %s", r.Version, name, checksumFile)
	}
	sums, err := get(ctx, sumsURL, current, 1<<20)
	if err != nil {
		return nil, err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == name {
			want = strings.ToLower(f[0])
		}
	}
	if want == "" {
		return nil, fmt.Errorf("в %s нет суммы для %s", checksumFile, name)
	}
	data, err := get(ctx, zipURL, current, maxDownload)
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != want {
		return nil, errors.New("контрольная сумма не совпала — файл повреждён, обновление отменено")
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("архив не открылся: %w", err)
	}
	for _, f := range zr.File {
		if f.Name != exeName {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		exe, err := io.ReadAll(io.LimitReader(rc, maxDownload))
		if err != nil {
			return nil, err
		}
		if !bytes.HasPrefix(exe, []byte("MZ")) {
			return nil, fmt.Errorf("%s в архиве — не программа Windows", exeName)
		}
		return exe, nil
	}
	return nil, fmt.Errorf("в архиве нет %s", exeName)
}

// Replace puts data in place of the running program exe. Windows doesn't let a running exe be
// overwritten but does let it be renamed: it becomes exe.old, removed by CleanUp on the next start.
func Replace(exe string, data []byte) error {
	next, old := exe+".new", exe+".old"
	if err := writeSynced(next, data); err != nil {
		os.Remove(next)
		return err
	}
	os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		os.Remove(next)
		return err
	}
	if err := os.Rename(next, exe); err != nil {
		if back := os.Rename(old, exe); back != nil {
			return fmt.Errorf("%w; старая версия осталась в %s", err, old)
		}
		os.Remove(next)
		return err
	}
	return nil
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

// CleanUp removes what Replace left behind; false while the old program is still running.
func CleanUp(exe string) bool {
	err := os.Remove(exe + ".old")
	return err == nil || errors.Is(err, os.ErrNotExist)
}

func get(ctx context.Context, url, current string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "SubLETool/"+current)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("нет связи с GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub ответил HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("загрузка прервалась: %w", err)
	}
	if int64(len(b)) > limit {
		return nil, errors.New("файл слишком большой")
	}
	return b, nil
}
