package subs

import (
	"bytes"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// Decode converts subtitle file bytes to UTF-8 text. It understands UTF-8 (BOM stripped)
// and UTF-16 LE/BE with BOM. Bytes that are not valid UTF-8 are decoded as Windows-1251
// when the result is mostly Cyrillic, otherwise as Windows-1252, and warning says so.
func Decode(b []byte) (text, warning string) {
	switch {
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}):
		return decodeUTF16(b[2:], false), ""
	case bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		return decodeUTF16(b[2:], true), ""
	}
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	if utf8.Valid(b) {
		return string(b), ""
	}
	if s, err := charmap.Windows1251.NewDecoder().Bytes(b); err == nil && mostlyCyrillic(string(s)) {
		return string(s), "File is not valid UTF-8; decoded as Windows-1251 (Cyrillic). Check the result."
	}
	s, _ := charmap.Windows1252.NewDecoder().Bytes(b)
	return string(s), "File is not valid UTF-8; decoded as Windows-1252. Accented characters may be wrong."
}

func decodeUTF16(b []byte, bigEndian bool) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		if bigEndian {
			u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
		} else {
			u[i] = uint16(b[2*i+1])<<8 | uint16(b[2*i])
		}
	}
	return string(utf16.Decode(u))
}

func mostlyCyrillic(s string) bool {
	letters, cyr := 0, 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			letters++
			if unicode.Is(unicode.Cyrillic, r) {
				cyr++
			}
		}
	}
	return letters > 0 && cyr*2 > letters
}
