// Package redact masks sensitive identifiers and cleans untrusted text.
package redact

import (
	"regexp"
	"strings"
	"unicode"
)

const maxTextRunes = 200

// ponytail: regex covers CSI (ESC or C1), OSC and a trailing incomplete CSI.
// Not a full VT parser; any leftover ESC is dropped as a control char anyway.
var ansiRe = regexp.MustCompile(
	`(?:\x1b\[|\x{9b})[0-?]*[ -/]*(?:[@-~]|$)` +
		`|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\|$)`,
)

// dropRune reports whether r is invisible, control or private-use text that
// could hide or reorder content. Whitespace is kept so it can be collapsed.
func dropRune(r rune) bool {
	if unicode.IsControl(r) && !unicode.IsSpace(r) {
		return true
	}
	if unicode.In(r, unicode.Cf, unicode.Co) {
		return true
	}
	return r >= 0xE0000 && r <= 0xE007F
}

// MaskIBAN keeps the first 4 and last 4 characters, masking the rest.
// Inputs shorter than 12 characters (after removing spaces) are fully masked.
func MaskIBAN(s string) string {
	r := []rune(strings.Join(strings.Fields(s), ""))
	if len(r) < 12 {
		return strings.Repeat("*", len(r))
	}
	return string(r[:4]) + strings.Repeat("*", len(r)-8) + string(r[len(r)-4:])
}

// MaskCard returns "**** " followed by the last 4 characters.
// Inputs shorter than 5 characters (after removing spaces) return "****".
func MaskCard(s string) string {
	r := []rune(strings.Join(strings.Fields(s), ""))
	if len(r) < 5 {
		return "****"
	}
	return "**** " + string(r[len(r)-4:])
}

// CleanText removes ANSI escapes, control, invisible and private-use
// characters, collapses whitespace to single spaces, trims, and caps the
// result at 200 runes plus "…". It does not censor content.
func CleanText(s string) string {
	s = ansiRe.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if dropRune(r) {
			return -1
		}
		return r
	}, s)
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > maxTextRunes {
		return strings.TrimSpace(string(r[:maxTextRunes])) + "…"
	}
	return string(r)
}
