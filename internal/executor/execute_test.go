package executor

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zljsdsa123/qoder-cliproxy/internal/wire"
)

func TestPrepareBodyIncludesCNInferenceFields(t *testing.T) {
	got, err := prepareBody([]byte(`{"model":"qfmodel","messages":[{"role":"user","content":"hi"}]}`), "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"agent_id":"agent_common"`, `"model_key":"qfmodel"`, `"messages"`, `"stream":true`} {
		if !strings.Contains(string(got), key) {
			t.Errorf("body missing %s: %s", key, got)
		}
	}
}

func TestScanStreamUnwrapsSSEEnvelope(t *testing.T) {
	input := "data: {\"headers\":{},\"body\":\"{\\\"choices\\\":[{\\\"delta\\\":{\\\"content\\\":\\\"ok\\\"}}]}\",\"statusCodeValue\":200}\n\ndata: [DONE]\n\n"
	var chunks int
	folded, err := scanStream(strings.NewReader(input), func([]byte) error { chunks++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got := folded.content.String(); got != "ok" || chunks != 1 {
		t.Fatalf("content=%q chunks=%d", got, chunks)
	}
}

func TestScanStreamFoldsToolCallsUsageAndReasoning(t *testing.T) {
	input := strings.Join([]string{
		`data: {"choices":[{"index":0,"delta":{"reasoning_content":"think "}}]}`,
		`data: {"choices":[{"index":0,"delta":{"content":"hello "}}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"q\":"}}]}}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]}}]}`,
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":4}}`,
		`data: [DONE]`,
		``,
	}, "\n\n")
	folded, err := scanStream(strings.NewReader(input), nil)
	if err != nil {
		t.Fatal(err)
	}
	message := folded.message()
	if message["content"] != "hello " {
		t.Fatalf("content = %v", message["content"])
	}
	if message["reasoning_content"] != "think " {
		t.Fatalf("reasoning = %v", message["reasoning_content"])
	}
	calls, _ := message["tool_calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("tool_calls = %#v", message["tool_calls"])
	}
	call := calls[0].(map[string]any)
	fn := call["function"].(map[string]any)
	if fn["name"] != "lookup" || fn["arguments"] != `{"q":"x"}` || call["id"] != "call_1" {
		t.Fatalf("tool call = %#v", call)
	}
	if folded.finishReason() != "tool_calls" {
		t.Fatalf("finish reason = %q", folded.finishReason())
	}
	if string(folded.usage) != `{"prompt_tokens":3,"completion_tokens":4}` {
		t.Fatalf("usage = %s", folded.usage)
	}
}

func TestScanStreamToolCallOnlyIsNotEmpty(t *testing.T) {
	input := "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"noop\"}}]}}]}\n\ndata: [DONE]\n\n"
	folded, err := scanStream(strings.NewReader(input), nil)
	if err != nil {
		t.Fatal(err)
	}
	if folded.empty() {
		t.Fatal("tool-call-only stream reported empty")
	}
	if folded.finishReason() != "tool_calls" {
		t.Fatalf("finish reason = %q", folded.finishReason())
	}
}

func TestScanStreamErrorsOnEmptyStream(t *testing.T) {
	if _, err := scanStream(strings.NewReader(""), nil); err == nil {
		t.Fatal("expected an error for a stream with no chunks")
	}
}

func TestDecodeFrameSurfacesUpstreamErrorStatus(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  int
	}{
		{`{"body":"{\"msg\":\"quota\"}","statusCodeValue":402}`, http.StatusPaymentRequired},
		{`{"body":"{\"code\":\"403\",\"message\":\"access denied\"}","statusCodeValue":403}`, http.StatusForbidden},
	} {
		_, err := decodeFrame(tc.input)
		upstream, ok := err.(*wire.UpstreamError)
		if !ok || upstream.Status != tc.want {
			t.Fatalf("input=%s err = %#v, want status %d", tc.input, err, tc.want)
		}
	}
}

func TestDecodeFrameClassifiesNestedQueuedBusinessError(t *testing.T) {
	input := `{"body":"{\"code\":\"403\",\"message\":\"{\\\"code\\\":\\\"10605\\\",\\\"message\\\":\\\"{\\\\\\\"isQueued\\\\\\\":true,\\\\\\\"retryAfterSeconds\\\\\\\":30,\\\\\\\"serviceAvailable\\\\\\\":false}\\\"}\"}","statusCodeValue":403}`
	_, err := decodeFrame(input)
	business, ok := err.(*streamBusinessError)
	if !ok || business.Code != "10605" {
		t.Fatalf("err = %#v, want queued business error 10605", err)
	}

	classified := classifyStreamError(err, nil, "auth-queued")
	upstream, ok := classified.(*wire.UpstreamError)
	if !ok || upstream.Status != http.StatusTooManyRequests || !upstream.Retryable {
		t.Fatalf("classified error = %#v, want retryable 429", classified)
	}
}
