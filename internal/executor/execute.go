package executor

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/qoder-cliproxy/internal/hostrpc"
	"github.com/zljsdsa123/qoder-cliproxy/internal/qoder"
	"github.com/zljsdsa123/qoder-cliproxy/internal/quota"
	"github.com/zljsdsa123/qoder-cliproxy/internal/wire"
)

type chatRequest struct {
	Model       string           `json:"model"`
	Messages    []map[string]any `json:"messages"`
	Stream      bool             `json:"stream"`
	MaxTokens   int              `json:"max_tokens"`
	Temperature *float64         `json:"temperature"`
	Tools       []any            `json:"tools"`
}

func prepareBody(payload []byte, model, userType string) ([]byte, error) {
	var req chatRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("decode chat request: %w", err)
	}
	if req.Model == "" {
		req.Model = model
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = 8192
	}
	// Rewrite agent-specific system prompt openers before normalization, while
	// content is still in its original string / parts shape.
	rewriteAgentSystemPrompts(req.Messages)
	sanitizeMessages(req.Messages)
	requestID := qoder.NewID()
	businessID := qoder.NewID()
	messages := make([]map[string]any, 0, len(req.Messages))
	var system strings.Builder
	for _, message := range req.Messages {
		role, _ := message["role"].(string)
		if role == "system" || role == "developer" {
			if text := messageText(message); text != "" {
				if system.Len() > 0 {
					system.WriteByte('\n')
				}
				system.WriteString(text)
			}
			continue
		}
		messages = append(messages, normalizeMessage(message, req.Tools != nil))
	}
	prompt := ""
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i]["role"] == "user" {
			if text := messageText(messages[i]); text != "" {
				prompt = text
				break
			}
		}
	}
	modelConfig := map[string]any{"key": req.Model, "display_name": req.Model, "model": "", "format": "openai", "is_vl": false, "is_reasoning": false, "api_key": "", "url": "", "source": "system", "max_input_tokens": 180000}
	chatContext := map[string]any{"text": map[string]any{"type": "text", "text": prompt}, "extra": map[string]any{"context": []any{}, "modelConfig": modelConfig, "originalContent": map[string]any{"type": "text", "text": prompt}}, "features": []any{}}
	parameters := map[string]any{"max_tokens": req.MaxTokens}
	if req.Temperature != nil {
		parameters["temperature"] = *req.Temperature
	}
	business := map[string]any{"id": businessID, "begin_at": time.Now().UnixMilli(), "name": prompt, "product": "cli", "type": "agent", "stage": "start", "model_key": req.Model, "version": "1.1.75"}
	body := map[string]any{"request_id": requestID, "chat_record_id": businessID, "request_set_id": qoder.NewID(), "session_id": qoder.NewID(), "stream": true, "chat_task": "FREE_INPUT", "chat_context": chatContext, "is_reply": true, "is_retry": false, "session_type": "qodercli", "agent_id": "agent_common", "task_id": "common", "model_config": modelConfig, "messages": append(systemMessage(system.String()), messages...), "parameters": parameters, "aliyun_user_type": userType, "tools": req.Tools, "business": business}
	return json.Marshal(body)
}

func systemMessage(text string) []map[string]any {
	if text == "" {
		return nil
	}
	return []map[string]any{{"role": "system", "content": text}}
}

// streamResponse is the executor.execute_stream reply. Headers must be
// http.Header (map[string][]string): the host decodes it into that type, and a
// plain map[string]string fails with "cannot unmarshal string into []string".
type streamResponse struct {
	Headers http.Header                     `json:"headers,omitempty"`
	Chunks  []pluginapi.ExecutorStreamChunk `json:"chunks,omitempty"`
}

func Execute(raw []byte) ([]byte, error)       { return run(raw, false) }
func ExecuteStream(raw []byte) ([]byte, error) { return run(raw, true) }

func run(raw []byte, streaming bool) ([]byte, error) {
	var req pluginapi.ExecutorRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	cred, err := qoder.ParseCredential(req.StorageJSON)
	if err != nil {
		return nil, err
	}
	input := req.Payload
	if len(input) == 0 {
		input = req.OriginalRequest
	}
	body, err := prepareBody(input, req.Model, cred.UserType)
	if err != nil {
		return nil, err
	}
	proxy := qoder.EffectiveProxy(req.AuthMetadata, cred)
	if errGate := quota.Gate(cred, req.AuthID, proxy); errGate != nil {
		return nil, errGate
	}
	open := func() (*http.Response, error) {
		return qoder.PostInference(cred, body, proxy)
	}
	queueState := &queueRetryState{}
	queueRuntime := defaultQueueRetryRuntime()
	resp, err := openInferenceWithQueueRetry(open, queueState, queueRuntime, cred, req.AuthID)
	if err != nil {
		return nil, err
	}
	streamID := ""
	if streaming {
		var ext struct {
			StreamID string `json:"stream_id"`
		}
		_ = json.Unmarshal(raw, &ext)
		streamID = ext.StreamID
	}
	needsSSEFrame := clientNeedsSSEFrame(req.Metadata)
	if streamID != "" {
		go func() {
			emitted := false
			_, pumpErr := scanWithQueueRetry(resp, open, queueState, queueRuntime, func(chunk []byte) error {
				errEmit := hostrpc.StreamEmit(streamID, frameChunk(rewriteChunkModel(chunk, req.Model), needsSSEFrame))
				if errEmit == nil {
					emitted = true
				}
				return errEmit
			}, func() bool { return emitted }, nil, cred, req.AuthID)
			if pumpErr != nil {
				hostrpc.StreamEmitError(streamID, streamErrorMessage(pumpErr, cred, req.AuthID))
			}
			hostrpc.StreamClose(streamID)
		}()
		return wire.OKEnvelope(streamResponse{Headers: sseHeaders()})
	}
	var chunks []pluginapi.ExecutorStreamChunk
	folded, err := scanWithQueueRetry(resp, open, queueState, queueRuntime, func(chunk []byte) error {
		chunks = append(chunks, pluginapi.ExecutorStreamChunk{Payload: frameChunk(rewriteChunkModel(chunk, req.Model), needsSSEFrame)})
		return nil
	}, nil, func() { chunks = nil }, cred, req.AuthID)
	if err != nil {
		return nil, classifyStreamError(err, cred, req.AuthID)
	}
	if streaming {
		return wire.OKEnvelope(streamResponse{Headers: sseHeaders(), Chunks: chunks})
	}
	if folded.empty() {
		return nil, fmt.Errorf("Qoder stream produced no content or tool calls")
	}
	completion := map[string]any{
		"object": "chat.completion",
		"model":  req.Model,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       folded.message(),
			"finish_reason": folded.finishReason(),
		}},
	}
	if len(folded.usage) > 0 {
		completion["usage"] = folded.usage
	}
	payload, errMarshal := json.Marshal(completion)
	if errMarshal != nil {
		return nil, errMarshal
	}
	return wire.OKEnvelope(pluginapi.ExecutorResponse{Payload: payload})
}

// sseHeaders is the header set every streaming reply carries.
func sseHeaders() http.Header {
	return http.Header{"Content-Type": []string{"text/event-stream"}}
}

// rewriteChunkModel pins the chunk's "model" field to the model the client
// asked for. The upstream reports its own routing name (e.g. "auto"), which
// would make every response claim a model the caller never requested.
func rewriteChunkModel(chunk []byte, model string) []byte {
	model = strings.TrimSpace(model)
	if model == "" {
		return chunk
	}
	var parsed map[string]any
	if json.Unmarshal(chunk, &parsed) != nil {
		return chunk
	}
	current, _ := parsed["model"].(string)
	if current == model {
		return chunk
	}
	parsed["model"] = model
	rewritten, errMarshal := json.Marshal(parsed)
	if errMarshal != nil {
		return chunk
	}
	return rewritten
}

// frameChunk applies the client-facing SSE framing: chat-completions handlers
// add the "data: " prefix themselves, cross-format translators expect it.
func frameChunk(chunk []byte, needsSSEFrame bool) []byte {
	if !needsSSEFrame {
		return chunk
	}
	return append(append([]byte("data: "), chunk...), '\n', '\n')
}

func clientNeedsSSEFrame(metadata map[string]any) bool {
	path, _ := metadata["request_path"].(string)
	switch strings.ToLower(strings.TrimSpace(path)) {
	case "/v1/chat/completions", "/v1/completions":
		return false
	default:
		return true
	}
}

// classifyStreamError maps an in-stream business error onto a status-carrying
// error and records credential state (quota exhaustion, dead session). The HTTP
// status was 200, so the business code is the only signal available.
func classifyStreamError(err error, cred *qoder.Credential, authID string) error {
	var business *streamBusinessError
	if errors.As(err, &business) {
		return quota.ClassifyStream(cred, authID, business.Code, business.Message)
	}
	return err
}

// streamErrorMessage renders the mid-stream failure as a single error line for
// the client. Classification already updated the credential state; this only
// decides what text the client sees.
func streamErrorMessage(err error, cred *qoder.Credential, authID string) string {
	classified := classifyStreamError(err, cred, authID)
	return classified.Error()
}
