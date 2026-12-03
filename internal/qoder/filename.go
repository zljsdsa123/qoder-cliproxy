package qoder

import (
	"strings"
	"unicode"
)

// AuthFileName returns the credential file name the host persists. It prefers
// the account label (the Qoder login name, normally an email) because that is
// what the management panel shows; the 36-character uid is only a fallback.
//
// The host writes this name inside the auth directory and later derives a
// stable index from the path, so it must be a single, safe path component that
// ends in ".json".
func AuthFileName(c *Credential) string {
	const prefix = "qoder-"
	if c != nil {
		if label := sanitizeFileName(c.Name); label != "" {
			return prefix + label + ".json"
		}
		if uid := sanitizeFileName(c.UID); uid != "" {
			return prefix + uid + ".json"
		}
	}
	return prefix + "account.json"
}

// sanitizeFileName reduces a label to a safe single path component. Emails are
// already safe on every supported platform; the filter only guards against
// path separators, control characters and reserved names so a crafted label
// cannot escape the auth directory.
func sanitizeFileName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteByte('_')
		case unicode.IsControl(r):
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), " .")
	// Windows reserves these device names regardless of extension.
	switch strings.ToLower(out) {
	case "con", "prn", "aux", "nul":
		return ""
	}
	return out
}
