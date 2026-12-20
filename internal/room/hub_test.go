package room

import "testing"

func TestNormalizeCode(t *testing.T) {
	for in, want := range map[string]string{"abc": "ABC", " Ab12 ": "AB12", "XYZ123456789": "XYZ123456789"} {
		if got, err := NormalizeCode(in); err != nil || got != want {
			t.Errorf("NormalizeCode(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "  ", "has space", "a-b", "ıi", "ſ", "ABCDEFGHIJKLM", "émoji"} {
		if got, err := NormalizeCode(in); err == nil {
			t.Errorf("NormalizeCode(%q) = %q, want error", in, got)
		}
	}
}

func TestNormalizeName(t *testing.T) {
	for in, want := range map[string]string{"Sam": "Sam", "  Big   Al ": "Big Al", "Zoë": "Zoë"} {
		if got, err := NormalizeName(in); err != nil || got != want {
			t.Errorf("NormalizeName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "   ", "abcdefghijklmnopqrstu", "bell\a"} {
		if got, err := NormalizeName(in); err == nil {
			t.Errorf("NormalizeName(%q) = %q, want error", in, got)
		}
	}
}
