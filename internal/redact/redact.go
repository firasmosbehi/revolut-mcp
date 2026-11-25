// Package redact masks sensitive identifiers and cleans untrusted text.
package redact

import (
	"regexp"
	"strings"
	"unicode"
)

const maxTextRunes = 200

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

// MaskIBAN keeps the first 4 and last 4 characters, masking the rest.
// Inputs shorter than 9 characters are fully masked.
func MaskIBAN(s string) string {
	r := []rune(strings.Join(strings.Fields(s), ""))
	if len(r) < 9 {
		return strings.Repeat("*", len(r))
	}
	return string(r[:4]) + strings.Repeat("*", len(r)-8) + string(r[len(r)-4:])
}

// MaskCard returns "**** " followed by the last 4 characters.
func MaskCard(s string) string {
	r := []rune(strings.Join(strings.Fields(s), ""))
	if len(r) > 4 {
		r = r[len(r)-4:]
	}
	return "**** " + string(r)
}

// CleanText removes ANSI escapes and control characters, collapses whitespace
// to single spaces, trims, and caps the result at 200 runes plus "…".
// It does not censor content.
func CleanText(s string) string {
	s = ansiRe.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > maxTextRunes {
		return string(r[:maxTextRunes]) + "…"
	}
	return string(r)
}
