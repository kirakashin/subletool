package subs

import (
	"path/filepath"
	"regexp"
	"strings"
)

// langCodes maps target-language names (English and Russian) to ISO 639-1 codes.
var langCodes = map[string]string{
	"russian": "ru", "русский": "ru",
	"english": "en", "английский": "en",
	"ukrainian": "uk", "украинский": "uk",
	"belarusian": "be", "белорусский": "be",
	"german": "de", "немецкий": "de",
	"french": "fr", "французский": "fr",
	"spanish": "es", "испанский": "es",
	"italian": "it", "итальянский": "it",
	"portuguese": "pt", "португальский": "pt",
	"polish": "pl", "польский": "pl",
	"czech": "cs", "чешский": "cs",
	"dutch": "nl", "нидерландский": "nl", "голландский": "nl",
	"swedish": "sv", "шведский": "sv",
	"norwegian": "no", "норвежский": "no",
	"danish": "da", "датский": "da",
	"finnish": "fi", "финский": "fi",
	"turkish": "tr", "турецкий": "tr",
	"greek": "el", "греческий": "el",
	"hebrew": "he", "иврит": "he",
	"arabic": "ar", "арабский": "ar",
	"persian": "fa", "farsi": "fa", "персидский": "fa",
	"hindi": "hi", "хинди": "hi",
	"chinese": "zh", "китайский": "zh",
	"japanese": "ja", "японский": "ja",
	"korean": "ko", "корейский": "ko",
	"vietnamese": "vi", "вьетнамский": "vi",
	"thai": "th", "тайский": "th",
	"indonesian": "id", "индонезийский": "id",
	"hungarian": "hu", "венгерский": "hu",
	"romanian": "ro", "румынский": "ro",
	"bulgarian": "bg", "болгарский": "bg",
	"serbian": "sr", "сербский": "sr",
	"croatian": "hr", "хорватский": "hr",
	"georgian": "ka", "грузинский": "ka",
	"armenian": "hy", "армянский": "hy",
	"kazakh": "kk", "казахский": "kk",
	"uzbek": "uz", "узбекский": "uz",
}

var (
	reLangCode  = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,4})?$`)
	reNonSuffix = regexp.MustCompile(`[^\p{L}\p{N}-]+`)
)

// LangSuffix turns the user's target-language input into a filename suffix:
// known names → ISO code ("German" → "de"), codes pass through ("pt-BR" → "pt-br"),
// anything else → sanitised lowercase name ("Old English" → "old-english").
func LangSuffix(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if l == "" {
		return "ru"
	}
	if code, ok := langCodes[l]; ok {
		return code
	}
	if reLangCode.MatchString(l) {
		return l
	}
	if s := strings.Trim(reNonSuffix.ReplaceAllString(l, "-"), "-"); s != "" {
		return s
	}
	return "translated"
}

// sourceLangSuffixes are stripped from the input name before adding the target suffix,
// so "Movie.sub.1.eng.srt" → "Movie.sub.1.de.srt" rather than "Movie.sub.1.eng.de.srt".
var sourceLangSuffixes = []string{".eng", ".en"}

// OutputPath returns where the translation of srcPath into lang is written:
// same directory, source language suffix replaced, extension .srt for VTT/ASS input.
func OutputPath(srcPath, lang string) string {
	return filepath.Join(filepath.Dir(srcPath), OutputName(filepath.Base(srcPath), lang))
}

// OutputName is OutputPath for a bare file name.
func OutputName(base, lang string) string {
	ext := filepath.Ext(base)
	outExt := ext
	switch strings.ToLower(ext) {
	case ".vtt", ".ass", ".ssa":
		outExt = ".srt"
	}
	nameNoExt := strings.TrimSuffix(base, ext)
	lower := strings.ToLower(nameNoExt)
	for _, suf := range sourceLangSuffixes {
		if strings.HasSuffix(lower, suf) {
			nameNoExt = nameNoExt[:len(nameNoExt)-len(suf)]
			break
		}
	}
	return nameNoExt + "." + LangSuffix(lang) + outExt
}
