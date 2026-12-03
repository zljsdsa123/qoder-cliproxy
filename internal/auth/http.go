package auth

import (
	"bytes"
	"strings"
)

// truncateBody renders an already-read upstream error body for logs and error
// messages: whitespace collapsed and length capped.
func truncateBody(body []byte) string {
	compact := strings.Join(strings.Fields(string(bytes.TrimSpace(body))), " ")
	const limit = 400
	if len(compact) > limit {
		return compact[:limit] + "..."
	}
	return compact
}
