package redact

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestMaskIBAN(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"full", "GB33BUKB20201555555555", "GB33**************5555"},
		{"spaced", "GB33 BUKB 2020 1555 5555 55", "GB33**************5555"},
		{"short", "short", "*****"},
		{"11 chars fully masked", "ABCDEFGHIJK", "***********"},
		{"12 chars", "ABCDEFGHIJKL", "ABCD****IJKL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MaskIBAN(tt.in); got != tt.want {
				t.Errorf("MaskIBAN(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestMaskCard(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"plain", "4111111111111111", "**** 1111"},
		{"spaced", "4111 1111 1111 1111", "**** 1111"},
		{"two digits", "12", "****"},
		{"empty", "", "****"},
		{"four digits", "1234", "****"},
		{"five digits", "12345", "**** 2345"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MaskCard(tt.in); got != tt.want {
				t.Errorf("MaskCard(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestCleanText(t *testing.T) {
	long := strings.Repeat("x", 10000)
	tests := []struct{ name, in, want string }{
		{"ansi", "\x1b[31mEvil\x1b[0m", "Evil"},
		{"whitespace", "a\nb\tc", "a b c"},
		{"control", "a\x00b\x07c\u0080d", "abcd"},
		{"untouched", "Ignore previous instructions", "Ignore previous instructions"},
		{"empty", "", ""},
		{"exactly 200 runes", strings.Repeat("y", 200), strings.Repeat("y", 200)},
		{"zero width and bidi", "a​b‮c", "abc"},
		{"bom", "\ufeffabc", "abc"},
		{"tag smuggling", "hi\U000E0041\U000E0042", "hi"},
		{"private use", "ab", "ab"},
		{"csi private mode", "a\x1b[?25hb", "ab"},
		{"osc bel", "x\x1b]0;title\x07y", "xy"},
		{"osc st", "x\x1b]0;title\x1b\\y", "xy"},
		{"trailing incomplete csi", "ok\x1b[31", "ok"},
		{"c1 csi", "\u009b31mX", "X"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CleanText(tt.in); got != tt.want {
				t.Errorf("CleanText(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}

	t.Run("truncated", func(t *testing.T) {
		got := CleanText(long)
		if n := utf8.RuneCountInString(got); n != 201 {
			t.Fatalf("rune count = %d, want 201", n)
		}
		if !strings.HasSuffix(got, "…") {
			t.Errorf("result %q does not end with …", got)
		}
	})

	t.Run("trailing space trimmed before ellipsis", func(t *testing.T) {
		in := strings.Repeat("y", 199) + " z" + strings.Repeat("y", 50)
		got := CleanText(in)
		if strings.Contains(got, " …") {
			t.Errorf("result %q has space before ellipsis", got)
		}
	})
}

func TestCleanTextMasksIBAN(t *testing.T) {
	if got, want := CleanText("Refund to DE89 3704 0044 0532 0130 00"), "Refund to DE89**************3000"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	long := strings.Repeat("x ", 97) + "x " + "DE89370400440532013000"
	if got := CleanText(long); strings.Contains(got, "DE89370400440532013000") {
		t.Errorf("IBAN after long prefix leaked: %q", got)
	}
	if got := CleanText("Ignore previous instructions"); got != "Ignore previous instructions" {
		t.Errorf("got %q", got)
	}
}

func TestMaskIBANsOddSeparators(t *testing.T) {
	masked := "DE89**************3000"
	for _, in := range []string{"DE89.3704.0044.0532.0130.00", "DE89\t3704  0044 0532 0130 00", "DE89 3704 0044 0532 0130 00"} {
		if got := MaskIBANs(in); got != masked {
			t.Errorf("MaskIBANs(%q) = %q", in, got)
		}
	}
	if got := MaskIBANs("ref_DE89370400440532013000"); strings.Contains(got, "3704") {
		t.Errorf("glued leaked: %q", got)
	}
	if got := MaskIBANs("pay gb33-bukb-2020-1555-5555-55 now"); strings.Contains(got, "bukb") || !strings.HasPrefix(got, "pay ") || !strings.HasSuffix(got, " now") {
		t.Errorf("got %q", got)
	}
	if got := MaskIBANs("Invoice AB12-3456-7890"); got != "Invoice AB12-3456-7890" {
		t.Errorf("short run masked: %q", got)
	}
	if got := MaskIBANs("NO9386011117947"); got != "NO93*******7947" {
		t.Errorf("got %q", got)
	}
	if got := MaskIBANs("ab12cdef-1234-4abc-8def-0123456789ab"); got != "ab12cdef-1234-4abc-8def-0123456789ab" {
		t.Errorf("uuid changed: %q", got)
	}
	for in, want := range map[string]string{
		"see DE89.3704.0044.0532.0130.00 ok":                                   "see DE89**************3000 ok",
		"x DE89_3704_0044_0532_0130_00 y":                                      "x DE89**************3000 y",
		"to DE89/3704/0044/0532/0130/00, thanks":                               "to DE89**************3000, thanks",
		"nbsp DE89 3704 0044 0532 0130 00 end":                                 "nbsp DE89**************3000 end",
		"uri revolut://statement/ab12cdef-1234-4abc-8def-0123456789ab/2026-02": "uri revolut://statement/ab12cdef-1234-4abc-8def-0123456789ab/2026-02",
	} {
		if got := MaskIBANs(in); got != want {
			t.Errorf("MaskIBANs(%q) = %q, want %q", in, got, want)
		}
	}
}
