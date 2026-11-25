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

// ponytail: separators only between groups of 4 so a following word (e.g. " now") is not swallowed;
// a word right after an IBAN that ends on a 4-group boundary can still be absorbed (over-masking, never under-masking).
var ibanRunRe = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b|\b[A-Z]{2}[0-9]{2}(?:[\s._/\-\x{00A0}]{0,2}[A-Z0-9]{4}){2,7}(?:[\s._/\-\x{00A0}]{0,2}[A-Z0-9]{1,3})?\b`)
var uuidRe = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

var (
	wholeIBANRe = regexp.MustCompile(`^[A-Za-z]{2}[0-9]{2}[A-Za-z0-9]{11,30}$`)
	tokenSepRe  = regexp.MustCompile(`[_/.]`)
)

func alnumOnly(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

func maskRuns(s string) string {
	return ibanRunRe.ReplaceAllStringFunc(s, func(m string) string {
		if uuidRe.MatchString(m) {
			return m
		}
		c := alnumOnly(m)
		if len(c) < 15 { // shortest real IBAN (NO) is 15
			return m
		}
		return MaskIBAN(c)
	})
}

// MaskIBANs masks IBAN-shaped text in s, failing closed. If s as a whole is an
// IBAN with any separators (spaces, tabs, NBSP, dots, dashes, underscores,
// slashes) it is masked; otherwise every IBAN-shaped run is masked, also within
// each _ / . separated token. UUIDs are left intact.
func MaskIBANs(s string) string {
	if !uuidRe.MatchString(s) {
		if stripped := alnumOnly(s); wholeIBANRe.MatchString(stripped) {
			return MaskIBAN(stripped)
		}
	}
	// Whole-string pass first, so IBANs with . _ / separators inside a
	// sentence match before the token split below breaks them apart.
	s = maskRuns(s)
	seps := tokenSepRe.FindAllString(s, -1)
	toks := tokenSepRe.Split(s, -1)
	var b strings.Builder
	for i, t := range toks {
		b.WriteString(maskRuns(t))
		if i < len(seps) {
			b.WriteString(seps[i])
		}
	}
	return b.String()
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
// result at 200 runes plus "…". IBAN-shaped runs are masked before the cap so
// a cut cannot expose half of one. It does not otherwise censor content.
func CleanText(s string) string {
	s = ansiRe.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if dropRune(r) {
			return -1
		}
		return r
	}, s)
	r := []rune(MaskIBANs(strings.Join(strings.Fields(s), " ")))
	if len(r) > maxTextRunes {
		return strings.TrimSpace(string(r[:maxTextRunes])) + "…"
	}
	return string(r)
}
