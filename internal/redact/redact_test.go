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
		{"control", "a\x00b\x07c\u009bd", "abcd"},
		{"untouched", "Ignore previous instructions", "Ignore previous instructions"},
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
}
