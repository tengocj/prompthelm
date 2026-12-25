package redact

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSecretsRedactsCommonShapes(t *testing.T) {
	cases := []string{
		"Bearer abcdefghijklmnop",
		"sk-abcdefghijklmnop",
		"ghp_abcdefghijklmnop",
		"API_KEY=supersecretvalue",
		`"api_key": "abcdef"`,
		`{"token":"abcdefgh","password":"hunter2"}`,
		`password='hunter2secret'`,
		"https://user:hunter2secret@example.com/x",
		"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----",
	}
	for _, in := range cases {
		out := Secrets(in)
		if !strings.Contains(out, "[REDACTED") || out == in {
			t.Errorf("not redacted: %q -> %q", in, out)
		}
	}
	if got := Secrets("plain text"); got != "plain text" {
		t.Errorf("changed plain text: %q", got)
	}
}

func TestSanitizeStripsEscapesAndControls(t *testing.T) {
	in := "\x1b[31mred\x1b[0m\x1b]0;title\x07\x1b[2J\r\nnext\tcol\x7f"
	out := Clean(in)
	if strings.ContainsRune(out, 0x1b) {
		t.Fatalf("escape remained: %q", out)
	}
	if strings.Contains(out, "\r") || strings.Contains(out, "\x7f") {
		t.Fatalf("control remained: %q", out)
	}
	if !strings.Contains(out, "red") || !strings.Contains(out, "next") {
		t.Fatalf("lost text: %q", out)
	}
	if line := SanitizeLine("a\nb\tc"); line != "a b  c" {
		t.Fatalf("SanitizeLine=%q", line)
	}
	if got := StripANSI("\x1b[1mbold\x1b[0m"); got != "bold" {
		t.Fatalf("StripANSI=%q", got)
	}
	c1 := "\u0080\u009b2J\u009f"
	got := Clean(c1)
	if got != "^@^[2J^_" {
		t.Fatalf("C1 sanitize=%q", got)
	}
	if !utf8.ValidString(got) || strings.ContainsAny(got, "\u0080\u009b\u009f") {
		t.Fatalf("C1 control remained: %q", got)
	}
}

func TestTruncateAndTail(t *testing.T) {
	if got := Truncate("hello", 10); got != "hello" {
		t.Fatal(got)
	}
	if got := Truncate("héllo", 4); got != "hél…" {
		t.Fatalf("truncate runes: %q", got)
	}
	if got := Truncate("hello", 1); got != "…" {
		t.Fatal(got)
	}
	if got := TailRunes("abcdef", 4); got != "…def" {
		t.Fatalf("tail: %q", got)
	}
	if got := TailRunes("abc", 0); got != "" {
		t.Fatal(got)
	}
}
