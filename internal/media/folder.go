package media

import (
	"context"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
)

// MaxFolderFiles limits one folder scan (someone may pick a whole drive).
const MaxFolderFiles = 1000

// FolderFile is something ScanFolder found worth putting in the queue.
type FolderFile struct {
	Path string `json:"path"`
	Kind Kind   `json:"kind"`
	// Subs is the best subtitle file lying next to a video. The video's own track is
	// preferred; this one is for videos without a text track.
	Subs string `json:"subs,omitempty"`
}

// FolderScan is the result of ScanFolder.
type FolderScan struct {
	Files     []FolderFile `json:"files"`
	Skipped   int          `json:"skipped"`   // subtitle files left out: translations, extracted tracks, duplicates
	Truncated bool         `json:"truncated"` // stopped at MaxFolderFiles or because ctx ended
}

// ScanFolder finds videos and subtitles in root and its subfolders so that each film or episode
// comes up once: translations into the target language (".ru.srt" for targetSuffix "ru"), subtitles that
// belong to a video next to them and other language versions of the same subtitles are left out.
// Unreadable subfolders are skipped; only an unreadable root is an error.
func ScanFolder(ctx context.Context, root, targetSuffix string) (FolderScan, error) {
	res := FolderScan{Files: []FolderFile{}}
	var order []string // folders in walking order
	byDir := map[string][]string{}
	hasVideo := map[string]bool{}
	n := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		switch {
		case ctx.Err() != nil:
			res.Truncated = true
			return filepath.SkipAll
		case err != nil && p == root:
			return err
		case err != nil:
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		case d.IsDir():
			if p != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		kind := KindOf(p)
		if kind == KindOther || !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") || isSample(p) {
			return nil
		}
		if n == MaxFolderFiles {
			res.Truncated = true
			return filepath.SkipAll
		}
		n++
		dir := filepath.Dir(p)
		if byDir[dir] == nil {
			order = append(order, dir)
		}
		byDir[dir] = append(byDir[dir], p)
		hasVideo[dir] = hasVideo[dir] || kind == KindVideo
		return nil
	})
	if err != nil {
		return res, err
	}
	for _, dir := range order {
		if reSubsDir.MatchString(filepath.Base(dir)) && hasVideo[filepath.Dir(dir)] {
			res.Skipped += len(byDir[dir]) // "Subs/2_English.srt" of a release: the video has its tracks
			continue
		}
		files, skipped := pickFromDir(byDir[dir], targetSuffix)
		res.Files = append(res.Files, files...)
		res.Skipped += skipped
	}
	return res, nil
}

var (
	reSubsDir   = regexp.MustCompile(`(?i)^(subs?|subtitles?|субтитры)$`)
	reSample    = regexp.MustCompile(`(?i)(^|[._ -])sample$`)
	reExtracted = regexp.MustCompile(`(?i)\.sub\.\d+(\.[^.]+)*$`) // see OutputPath
)

func skipDir(name string) bool {
	switch strings.ToLower(name) {
	case "$recycle.bin", "system volume information", "sample", "samples":
		return true
	}
	return strings.HasPrefix(name, ".")
}

func stem(p string) string {
	b := filepath.Base(p)
	return strings.TrimSuffix(b, filepath.Ext(b))
}

func isSample(p string) bool { return reSample.MatchString(stem(p)) }

// pickFromDir chooses among the files of one folder.
func pickFromDir(paths []string, targetSuffix string) (files []FolderFile, skipped int) {
	videos := map[string][]int{} // lower-case stem → indexes in files (Movie.mkv and Movie.mp4 may both exist)
	for _, p := range paths {
		if KindOf(p) == KindVideo {
			s := strings.ToLower(stem(p))
			videos[s] = append(videos[s], len(files))
			files = append(files, FolderFile{Path: p, Kind: KindVideo})
		}
	}
	best := map[string]int{}       // index in files (or of the video) → score of the chosen subtitles
	standalone := map[string]int{} // subtitle base name → index in files
	for _, p := range paths {
		if KindOf(p) != KindSubtitle {
			continue
		}
		name := strings.ToLower(stem(p))
		if strings.HasSuffix(name, "."+strings.ToLower(targetSuffix)) {
			skipped++ // already in the target language
			continue
		}
		if v := reExtracted.ReplaceAllString(name, ""); v != name && videos[v] != nil {
			skipped++ // extracted from this video earlier
			continue
		}
		base, score := subtitleBase(name)
		if idx := videoFor(videos, name, base); idx != nil {
			skipped++
			key := "v:" + files[idx[0]].Path
			if old, ok := best[key]; !ok || score < old {
				best[key] = score
				for _, i := range idx {
					files[i].Subs = p
				}
			}
			continue
		}
		key := "s:" + base
		if i, ok := standalone[base]; ok {
			skipped++ // the same subtitles in another language or format
			if score < best[key] {
				best[key], files[i].Path = score, p
			}
			continue
		}
		standalone[base], best[key] = len(files), score
		files = append(files, FolderFile{Path: p, Kind: KindSubtitle})
	}
	return files, skipped
}

func videoFor(videos map[string][]int, name, base string) []int {
	if idx := videos[name]; idx != nil {
		return idx
	}
	return videos[base]
}

// Language tags that subtitle file names end with ("Movie.fr.srt", "Movie.eng.sdh.srt").
var subtitleTags = func() map[string]int {
	m := map[string]int{"en": 0, "eng": 0, "english": 0, "forced": 20, "sdh": 1, "cc": 1}
	for _, l := range strings.Fields("ru rus uk ukr de ger deu fr fre fra es spa it ita pt por pl pol ja jpn ko kor zh chi zho " +
		"nl dut nld sv swe no nor da dan fi fin cs cze ces tr tur ar ara he heb hu hun ro rum ron el gre ell bg bul") {
		m[l] = 10
	}
	return m
}()

// subtitleBase cuts language tags off a subtitle's lower-case stem; the lower the score, the better a source
// for translation: English, then untagged, then other languages, forced-only subtitles last.
func subtitleBase(name string) (base string, score int) {
	tagged := false
	for {
		i := strings.LastIndexByte(name, '.')
		if i <= 0 {
			break
		}
		s, ok := subtitleTags[name[i+1:]]
		if !ok {
			break
		}
		name, score, tagged = name[:i], score+s, true
	}
	if !tagged {
		score = 5
	}
	return name, score
}
