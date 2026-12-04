package executor

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	claudeIdentity = "You are Claude Code, Anthropic's official CLI for Claude."
	claudeGitLine  = "Main branch (you will usually use this for PRs)"
)

func TestSanitizeBlockedTemplates(t *testing.T) {
	text := claudeIdentity + "\n" + claudeGitLine
	got := sanitizeBlockedTemplates(text)
	if strings.Contains(got, claudeIdentity) || strings.Contains(got, claudeGitLine) {
		t.Fatalf("blocked phrases survived: %s", got)
	}
	if !strings.Contains(got, "official CLI tool for Claude.") {
		t.Errorf("identity not rewritten: %s", got)
	}
	if !strings.Contains(got, "Default branch (you will usually use this for PRs)") {
		t.Errorf("git line not rewritten: %s", got)
	}
}

func TestSanitizeBlockedTemplatesIdempotent(t *testing.T) {
	once := sanitizeBlockedTemplates(claudeIdentity + " " + claudeGitLine)
	if twice := sanitizeBlockedTemplates(once); twice != once {
		t.Fatalf("second pass changed text: %q -> %q", once, twice)
	}
}

func TestPrepareBodySanitizesStringContent(t *testing.T) {
	in := `{"model":"qfmodel","messages":[` +
		`{"role":"system","content":"` + claudeIdentity + `"},` +
		`{"role":"user","content":"hi"}]}`
	body, err := prepareBody([]byte(in), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "official CLI for Claude.") {
		t.Errorf("blocked identity sent upstream: %s", body)
	}
	var obj map[string]any
	if errMarshal := json.Unmarshal(body, &obj); errMarshal != nil {
		t.Fatal(errMarshal)
	}
	// The system text is folded into the first message of the upstream request.
	first := obj["messages"].([]any)[0].(map[string]any)
	content, _ := first["content"].(string)
	if !strings.Contains(content, "You are a Claude agent, built on Anthropic's Claude Agent SDK.") {
		t.Errorf("rewritten identity missing from system message: %v", content)
	}
	last := obj["messages"].([]any)[1].(map[string]any)
	if last["content"] != "hi" {
		t.Errorf("user message changed: %v", last["content"])
	}
}

func TestPrepareBodySanitizesPartsContent(t *testing.T) {
	in := `{"model":"qfmodel","messages":[{"role":"user","content":[` +
		`{"type":"text","text":"` + claudeGitLine + `"},` +
		`{"type":"image_url","image_url":{"url":"data:image/png;base64,AA=="}}]}]}`
	body, err := prepareBody([]byte(in), "", "")
	if err != nil {
		t.Fatal(err)
	}
	out := string(body)
	if strings.Contains(out, claudeGitLine) {
		t.Errorf("blocked git line sent upstream: %s", out)
	}
	if !strings.Contains(out, "Default branch (you will usually use this for PRs)") {
		t.Errorf("rewritten git line missing: %s", out)
	}
	if !strings.Contains(out, "data:image/png;base64,AA==") {
		t.Errorf("image part dropped: %s", out)
	}
}

func TestRewriteAgentTextVariants(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{
			name: "Claude Code identity",
			in:   "You are Claude Code, Anthropic's official CLI for Claude.",
			want: "You are a Claude agent, built on Anthropic's Claude Agent SDK.",
		},
		{
			name: "harness opener",
			in:   "You are an AI agent powered by DeepSeek Harness.",
			want: "You are an AI agent, powered by DeepSeek Harness.",
		},
		{
			name: "Kimi Code identity",
			in:   "You are Kimi Code, an AI coding agent.",
			want: "You are a coding agent, an AI coding agent.",
		},
		{
			name: "named agent opener",
			in:   "You are ZCode, an autonomous coding assistant.",
			want: "You are ZCode. You are an autonomous coding assistant.",
		},
		{
			name: "Qoder identity is preserved",
			in:   "You are Qoder, an AI coding agent.",
			want: "You are Qoder, an AI coding agent.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := rewriteAgentText(tc.in); got != tc.want {
				t.Errorf("rewriteAgentText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestRewriteAgentSystemPromptsDoesNotChangeUserMessages(t *testing.T) {
	messages := []map[string]any{
		{"role": "system", "content": "You are Kimi Code, an AI coding agent."},
		{"role": "developer", "content": []any{map[string]any{"type": "text", "text": "You are ZCode, an autonomous coding assistant."}}},
		{"role": "user", "content": "You are Kimi Code, an AI coding agent."},
	}
	rewriteAgentSystemPrompts(messages)
	if got := messages[0]["content"]; got != "You are a coding agent, an AI coding agent." {
		t.Errorf("system prompt = %v", got)
	}
	developer := messages[1]["content"].([]any)[0].(map[string]any)["text"]
	if developer != "You are ZCode. You are an autonomous coding assistant." {
		t.Errorf("developer prompt = %v", developer)
	}
	if got := messages[2]["content"]; got != "You are Kimi Code, an AI coding agent." {
		t.Errorf("user message was rewritten: %v", got)
	}
}

func TestSanitizeMessagesNoMatchKeepsText(t *testing.T) {
	messages := []map[string]any{{"role": "user", "content": "plain text"}}
	sanitizeMessages(messages)
	if messages[0]["content"] != "plain text" {
		t.Fatalf("unrelated content changed: %v", messages[0]["content"])
	}
}
