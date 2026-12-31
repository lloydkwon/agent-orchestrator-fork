package domain

import "testing"

func TestLadoOwnerMarkRoundTrip(t *testing.T) {
	value := LadoOwnerMark("k1", "proj-12")
	if value != "k1:proj-12" {
		t.Fatalf("mark = %q", value)
	}
	key, id, ok := ParseLadoOwnerMark(value)
	if !ok || key != "k1" || id != "proj-12" {
		t.Fatalf("parse = %q %q %v", key, id, ok)
	}
	// A session id may itself hold a colon; the key never does.
	key, id, ok = ParseLadoOwnerMark(LadoOwnerMark("k1", "a:b"))
	if !ok || key != "k1" || id != "a:b" {
		t.Fatalf("parse colon id = %q %q %v", key, id, ok)
	}
}

func TestLadoOwnerMarkEmptyParts(t *testing.T) {
	for _, tc := range []struct {
		key string
		id  SessionID
	}{{"", "s"}, {"k", ""}, {"", ""}, {"a:b", "s"}} {
		if got := LadoOwnerMark(tc.key, tc.id); got != "" {
			t.Errorf("LadoOwnerMark(%q, %q) = %q, want empty", tc.key, tc.id, got)
		}
	}
}

func TestParseLadoOwnerMarkRejectsOtherShapes(t *testing.T) {
	for _, value := range []string{"", "k", ":s", "k:", ":", "1"} {
		if _, _, ok := ParseLadoOwnerMark(value); ok {
			t.Errorf("ParseLadoOwnerMark(%q) ok, want failure", value)
		}
	}
}
