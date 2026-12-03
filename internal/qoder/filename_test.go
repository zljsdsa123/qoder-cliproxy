package qoder

import "testing"

func TestAuthFileNamePrefersLabel(t *testing.T) {
	c := &Credential{UID: "01a23986-65fb-779b-9679-91cc1027a531", Name: "1006939585@qq.com"}
	if got := AuthFileName(c); got != "qoder-1006939585@qq.com.json" {
		t.Fatalf("AuthFileName = %q", got)
	}
}

func TestAuthFileNameFallsBackToUID(t *testing.T) {
	c := &Credential{UID: "01a23986-65fb-779b-9679-91cc1027a531"}
	if got := AuthFileName(c); got != "qoder-01a23986-65fb-779b-9679-91cc1027a531.json" {
		t.Fatalf("AuthFileName = %q", got)
	}
}

func TestAuthFileNameHandlesMissingIdentity(t *testing.T) {
	if got := AuthFileName(nil); got != "qoder-account.json" {
		t.Fatalf("AuthFileName(nil) = %q", got)
	}
	if got := AuthFileName(&Credential{}); got != "qoder-account.json" {
		t.Fatalf("AuthFileName(empty) = %q", got)
	}
}

func TestAuthFileNameSanitizesUnsafeLabels(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		// Leading dots are trimmed so the file cannot become hidden.
		{"../../etc/passwd", "qoder-_.._etc_passwd.json"},
		{"a/b\\c", "qoder-a_b_c.json"},
		{"bad:name*?", "qoder-bad_name__.json"},
		{"  spaced  ", "qoder-spaced.json"},
		{"line\nbreak", "qoder-line_break.json"},
	} {
		if got := AuthFileName(&Credential{Name: tc.name}); got != tc.want {
			t.Errorf("AuthFileName(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestAuthFileNameRejectsReservedNames(t *testing.T) {
	// A reserved device name cannot be a file on Windows; fall back to the uid.
	c := &Credential{Name: "CON", UID: "u1"}
	if got := AuthFileName(c); got != "qoder-u1.json" {
		t.Fatalf("AuthFileName = %q", got)
	}
}

func TestAuthFileNameIsSinglePathComponent(t *testing.T) {
	c := &Credential{Name: "user@example.com", UID: "u1"}
	name := AuthFileName(c)
	for _, r := range name {
		if r == '/' || r == '\\' {
			t.Fatalf("file name contains a path separator: %q", name)
		}
	}
	if len(name) < len(".json") || name[len(name)-5:] != ".json" {
		t.Fatalf("file name must end in .json: %q", name)
	}
}
