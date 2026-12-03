package executor

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/qoder-cliproxy/internal/qoder"
)

// TestRunNonStreamingAggregation points the inference endpoint at a local
// server (httptest cannot stand in for the real gateway otherwise) and asserts
// the non-streaming response is folded from the SSE stream.

func TestClientNeedsSSEFrame(t *testing.T) {
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"/v1/chat/completions", false},
		{"/v1/completions", false},
		{"/v1/messages", true},
		{"", true},
	} {
		if got := clientNeedsSSEFrame(map[string]any{"request_path": tc.path}); got != tc.want {
			t.Errorf("clientNeedsSSEFrame(%q) = %t, want %t", tc.path, got, tc.want)
		}
	}
}

func TestFrameChunkRespectsFraming(t *testing.T) {
	chunk := []byte(`{"choices":[]}`)
	if got := frameChunk(chunk, false); string(got) != string(chunk) {
		t.Fatalf("unframed chunk = %q", got)
	}
	if got := frameChunk(chunk, true); string(got) != "data: {\"choices\":[]}\n\n" {
		t.Fatalf("framed chunk = %q", got)
	}
}

// TestRunNonStreamingAggregation drives run() against a fake upstream
// configured through the inference endpoint override.
func TestRunNonStreamingAggregation(t *testing.T) {
	upstreamBody := strings.Join([]string{
		`data: {"choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":""}]}`,
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":2}}`,
		`data: [DONE]`,
		``,
	}, "\n\n")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, errRead := io.ReadAll(r.Body); errRead != nil {
			t.Errorf("read body: %v", errRead)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(upstreamBody))
	}))
	defer server.Close()
	qoder.SetInferenceURLForTest(server.URL)
	t.Cleanup(qoder.ResetInferenceURLForTest)

	storage, err := json.Marshal(&qoder.Credential{AccessToken: "a", RefreshToken: "r", UID: "u", MachineID: "m"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(pluginapi.ExecutorRequest{
		Model:       "qfmodel",
		Payload:     []byte(`{"model":"qfmodel","messages":[{"role":"user","content":"hi"}]}`),
		StorageJSON: storage,
		Metadata:    map[string]any{"request_path": "/v1/chat/completions"},
	})
	if err != nil {
		t.Fatal(err)
	}

	out, err := Execute(raw)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	var envelope struct {
		OK     bool                       `json:"ok"`
		Result pluginapi.ExecutorResponse `json:"result"`
	}
	if errUnmarshal := json.Unmarshal(out, &envelope); errUnmarshal != nil || !envelope.OK {
		t.Fatalf("envelope = %s", out)
	}
	var completion map[string]any
	if errUnmarshal := json.Unmarshal(envelope.Result.Payload, &completion); errUnmarshal != nil {
		t.Fatalf("completion = %s", envelope.Result.Payload)
	}
	choices := completion["choices"].([]any)
	message := choices[0].(map[string]any)["message"].(map[string]any)
	if message["content"] != "hi" {
		t.Fatalf("content = %v", message["content"])
	}
	if choices[0].(map[string]any)["finish_reason"] != "stop" {
		t.Fatalf("finish_reason = %v", choices[0].(map[string]any)["finish_reason"])
	}
	if _, ok := completion["usage"]; !ok {
		t.Fatalf("completion has no usage: %s", envelope.Result.Payload)
	}
}
