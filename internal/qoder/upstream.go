package qoder

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const defaultInferenceURL = "https://gateway.qoder.com.cn/algo/api/v2/service/pro/sse/agent_chat_generation?FetchKeys=llm_model_result&AgentId=agent_common&Encode=1"

// inferenceURL is a variable so tests can point the inference leg at a local
// server. Production always uses defaultInferenceURL.
var inferenceURL = defaultInferenceURL

// SetInferenceURLForTest redirects the inference endpoint. Tests only; restore
// with ResetInferenceURLForTest.
func SetInferenceURLForTest(endpoint string) {
	inferenceURL = endpoint
}

// ResetInferenceURLForTest restores the production inference endpoint.
func ResetInferenceURLForTest() {
	inferenceURL = defaultInferenceURL
}

// PostInference sends one signed chat request. The SSE client has no total
// timeout, so long generations are never truncated.
func PostInference(c *Credential, body []byte, proxy string) (*http.Response, error) {
	encoded := []byte(qoderEncode(body))
	h, errSign := Sign(c, inferenceURL, encoded, "", time.Now())
	if errSign != nil {
		return nil, errSign
	}
	req, errReq := http.NewRequest(http.MethodPost, inferenceURL, bytes.NewReader(encoded))
	if errReq != nil {
		return nil, errReq
	}
	for k, v := range h {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cosy-Data-Policy", "agree")
	req.Header.Set("Cosy-Business-Product", "cli")
	req.Header.Set("Cosy-Business-Type", "agent")
	req.Header.Set("Cosy-Scene", "assistant")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Login-Version", "v2")
	req.Header.Set("User-Agent", "undici")
	req.Header.Set("Cache-Control", "no-cache")
	resp, errDo := ChatClient(proxy).Do(req)
	if errDo != nil {
		return nil, fmt.Errorf("qoder upstream: %w", errDo)
	}
	return resp, nil
}

func ErrorBody(resp *http.Response) string {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return strings.TrimSpace(string(b))
}
