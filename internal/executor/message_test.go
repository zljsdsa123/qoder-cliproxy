package executor

import (
	"encoding/json"
	"testing"
)

func TestNormalizeMessageHoistsToolCalls(t *testing.T) {
	raw := []byte(`{"model":"qfmodel","tools":[{"type":"function","function":{"name":"Bash","parameters":{"type":"object"}}}],"messages":[
		{"role":"developer","content":"be brief"},
		{"role":"user","content":"run ls"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"Bash","arguments":{"cmd":"ls"}}}]},
		{"role":"tool","tool_call_id":"c1","name":"Bash","content":"file1"}
	]}`)
	body, err := prepareBody(raw, "qfmodel", "")
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Messages []map[string]any `json:"messages"`
	}
	if errUnmarshal := json.Unmarshal(body, &parsed); errUnmarshal != nil {
		t.Fatal(errUnmarshal)
	}
	// developer + user -> system hoisted, user, assistant, tool
	if len(parsed.Messages) != 4 {
		t.Fatalf("messages = %#v", parsed.Messages)
	}
	if parsed.Messages[0]["role"] != "system" || parsed.Messages[0]["content"] != "be brief" {
		t.Fatalf("developer message = %#v", parsed.Messages[0])
	}
	assistant := parsed.Messages[2]
	calls, ok := assistant["tool_calls"].([]any)
	if !ok || len(calls) != 1 {
		t.Fatalf("assistant tool_calls = %#v", assistant["tool_calls"])
	}
	call := calls[0].(map[string]any)
	fn := call["function"].(map[string]any)
	if fn["name"] != "Bash" || fn["arguments"] != `{"cmd":"ls"}` {
		t.Fatalf("tool call = %#v", call)
	}
	if assistant["content"] != "" {
		t.Fatalf("assistant content = %#v, want empty string", assistant["content"])
	}
	tool := parsed.Messages[3]
	if tool["tool_call_id"] != "c1" || tool["name"] != "Bash" || tool["content"] != "file1" {
		t.Fatalf("tool message = %#v", tool)
	}
}

func TestNormalizeMessageFoldsToolCallsWithoutTools(t *testing.T) {
	raw := []byte(`{"model":"qfmodel","messages":[
		{"role":"user","content":"run"},
		{"role":"assistant","content":"","tool_calls":[{"id":"c1","function":{"name":"Bash","arguments":"{}"}}]}
	]}`)
	body, err := prepareBody(raw, "qfmodel", "")
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Messages []map[string]any `json:"messages"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		t.Fatal("decode")
	}
	assistant := parsed.Messages[1]
	if _, has := assistant["tool_calls"]; has {
		t.Fatalf("tool_calls must be folded into text when tools are absent: %#v", assistant)
	}
	content, _ := assistant["content"].(string)
	if content == "" || !contains(content, "Tool calls:") {
		t.Fatalf("folded content = %q", content)
	}
}

func TestNormalizeMessageKeepsContentParts(t *testing.T) {
	raw := []byte(`{"model":"qfmodel","messages":[
		{"role":"user","content":[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"https://x/y.png"}}]}
	]}`)
	body, err := prepareBody(raw, "qfmodel", "")
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Messages []map[string]any `json:"messages"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		t.Fatal("decode")
	}
	if _, ok := parsed.Messages[0]["content"].([]any); !ok {
		t.Fatalf("parts array was flattened: %#v", parsed.Messages[0]["content"])
	}
}

func TestMessageTextFallsBackToContents(t *testing.T) {
	if got := messageText(map[string]any{"contents": []any{map[string]any{"text": "hi"}}}); got != "hi" {
		t.Fatalf("messageText = %q", got)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
