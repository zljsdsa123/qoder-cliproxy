package executor

import (
	"encoding/json"
	"strings"
)

// Qoder's upstream accepts OpenAI-shaped messages, but only when the shapes are
// canonical: content is a plain string (or a text/image parts array), assistant
// tool calls use {id,type,function:{name,arguments}}, and tool results carry
// tool_call_id. Clients (Claude Code, Codex, OpenAI SDKs) send several variants
// that the upstream rejects, so every message is normalized before it is sent.
//
// Previously planned tool calls whose result never arrived are summarized into
// text: an assistant turn with an unresolved tool call makes the upstream drop
// the conversation instead of answering.

// messageText extracts the text of a message, accepting both the OpenAI
// "content" field and the Qoder "contents" fallback.
func messageText(message map[string]any) string {
	if text := normalizeContent(message["content"]); strings.TrimSpace(text) != "" {
		return text
	}
	return normalizeContent(message["contents"])
}

// normalizeContent flattens a message body into text. Arrays of text parts are
// joined; non-text parts degrade to a JSON rendering rather than vanishing.
func normalizeContent(content any) string {
	switch value := content.(type) {
	case nil:
		return ""
	case string:
		return value
	case []any:
		parts := make([]string, 0, len(value))
		for _, item := range value {
			if text := normalizeContentPart(item); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n\n")
	case map[string]any:
		return normalizeContentPart(value)
	default:
		raw, errMarshal := json.Marshal(value)
		if errMarshal != nil {
			return ""
		}
		return string(raw)
	}
}

func normalizeContentPart(part any) string {
	switch value := part.(type) {
	case string:
		return value
	case map[string]any:
		if text, ok := value["text"].(string); ok {
			return text
		}
		raw, errMarshal := json.Marshal(value)
		if errMarshal != nil {
			return ""
		}
		return string(raw)
	default:
		return ""
	}
}

// normalizeMessage rebuilds one message in the canonical Qoder shape.
func normalizeMessage(message map[string]any, toolsEnabled bool) map[string]any {
	role, _ := message["role"].(string)
	if role == "" {
		role = "user"
	}
	if role == "developer" {
		role = "system"
	}
	out := map[string]any{"role": role}

	text := messageText(message)
	content := message["content"]

	switch role {
	case "assistant":
		// Assistant text is a plain string; an assistant turn that only issued
		// tool calls carries an empty content.
		out["content"] = text
		if toolsEnabled {
			if calls := normalizeToolCalls(message["tool_calls"]); len(calls) > 0 {
				out["tool_calls"] = calls
			}
		} else if rawCalls, ok := message["tool_calls"].([]any); ok && len(rawCalls) > 0 {
			// Without tools the upstream cannot take structured calls: fold them
			// into the transcript as text so the history stays readable.
			out["content"] = joinSections(text, renderToolCalls(rawCalls))
		}
	case "tool":
		out["content"] = text
		if name, ok := message["name"].(string); ok && strings.TrimSpace(name) != "" {
			out["name"] = strings.TrimSpace(name)
		}
		if callID, ok := message["tool_call_id"].(string); ok && strings.TrimSpace(callID) != "" {
			out["tool_call_id"] = strings.TrimSpace(callID)
		}
	default:
		// User/system messages keep their parts array (text and images).
		if parts, ok := content.([]any); ok {
			out["content"] = parts
			return out
		}
		out["content"] = text
	}
	return out
}

// normalizeToolCalls canonicalizes the several tool-call shapes clients send:
// arguments as an object instead of a JSON string, a missing type, a missing
// name, or an OpenAI raw-object form.
func normalizeToolCalls(raw any) []any {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	calls := make([]any, 0, len(items))
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		function, _ := entry["function"].(map[string]any)
		name, _ := function["name"].(string)
		arguments := normalizeArguments(function["arguments"])
		if strings.TrimSpace(name) == "" && strings.TrimSpace(arguments) == "" {
			continue
		}
		callType, _ := entry["type"].(string)
		if strings.TrimSpace(callType) == "" {
			callType = "function"
		}
		call := map[string]any{
			"type": callType,
			"function": map[string]any{
				"name":      name,
				"arguments": arguments,
			},
		}
		if id, ok := entry["id"].(string); ok && strings.TrimSpace(id) != "" {
			call["id"] = id
		}
		calls = append(calls, call)
	}
	if len(calls) == 0 {
		return nil
	}
	return calls
}

// normalizeArguments always yields a JSON string, which is what the upstream
// expects; structured arguments are marshalled back.
func normalizeArguments(raw any) string {
	switch value := raw.(type) {
	case nil:
		return ""
	case string:
		return value
	default:
		encoded, errMarshal := json.Marshal(value)
		if errMarshal != nil {
			return ""
		}
		return string(encoded)
	}
}

// renderToolCalls turns unresolved tool calls into a plain text block.
func renderToolCalls(calls []any) string {
	if len(calls) == 0 {
		return ""
	}
	encoded, errMarshal := json.Marshal(calls)
	if errMarshal != nil {
		return ""
	}
	return "Tool calls:\n" + string(encoded)
}

func joinSections(first, second string) string {
	switch {
	case strings.TrimSpace(first) == "":
		return second
	case strings.TrimSpace(second) == "":
		return first
	default:
		return first + "\n\n" + second
	}
}
