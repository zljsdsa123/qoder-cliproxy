package executor

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/zljsdsa123/qoder-cliproxy/internal/wire"
)

// upstreamFrame is the outer Qoder SSE envelope. The real payload sits either in
// "body" (as a JSON-encoded string or an object) or is the frame itself.
type upstreamFrame struct {
	Body            json.RawMessage `json:"body"`
	StatusCodeValue int             `json:"statusCodeValue"`
}

// streamEvent is the subset of one decoded upstream chunk the aggregator needs.
// Unknown fields are ignored: the same struct feeds both passthrough chunks and
// the folded non-streaming response.
type streamEvent struct {
	Choices []struct {
		Index        int             `json:"index"`
		Delta        json.RawMessage `json:"delta"`
		FinishReason string          `json:"finish_reason"`
	} `json:"choices"`
	Usage json.RawMessage `json:"usage"`
}

// deltaFields mirrors the OpenAI delta shape plus the reasoning field Qoder
// emits. tool_calls is kept raw because the fragments are cumulative.
type deltaFields struct {
	Content          *string         `json:"content"`
	ReasoningContent *string         `json:"reasoning_content"`
	ToolCalls        json.RawMessage `json:"tool_calls"`
}

// scanStream reads the upstream SSE stream, invoking emit for each decoded JSON
// chunk, and returns the folded non-streaming message plus usage. Chunks with no
// content and no tool calls are still emitted (they may carry finish_reason or
// usage) but do not by themselves make the result non-empty.
func scanStream(resp io.Reader, emit func([]byte) error) (*foldedMessage, error) {
	scanner := bufio.NewScanner(resp)
	scanner.Buffer(make([]byte, 4096), 8<<20)
	folded := &foldedMessage{toolCalls: map[int]*toolCallAccumulator{}}
	sawChunk := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			sawChunk = true
			break
		}
		payload, errDecode := decodeFrame(data)
		if errDecode != nil {
			return nil, errDecode
		}
		if payload == nil {
			continue
		}
		sawChunk = true
		folded.absorb(payload)
		if emit != nil {
			if errEmit := emit(payload); errEmit != nil {
				return nil, errEmit
			}
		}
	}
	if errScan := scanner.Err(); errScan != nil {
		return nil, errScan
	}
	if !sawChunk {
		return nil, fmt.Errorf("Qoder stream ended without any chunk or [DONE]")
	}
	return folded, nil
}

// streamBusinessError is an upstream error reported inside a 200-status SSE
// frame: Qoder signals quota exhaustion and dead sessions this way.
type streamBusinessError struct {
	Code              string
	Message           string
	RetryAfterSeconds int
}

func (e *streamBusinessError) Error() string {
	if e.Code == "" {
		return e.Message
	}
	return e.Code + ": " + e.Message
}

// decodeFrame unwraps the outer envelope and returns the inner JSON chunk, or
// nil when the line carries no usable payload. A frame carrying an upstream
// error status is returned as an error so it surfaces instead of being emitted
// to the client as normal content.
func decodeFrame(data string) ([]byte, error) {
	var frame upstreamFrame
	if json.Unmarshal([]byte(data), &frame) == nil && len(frame.Body) > 0 {
		var inner string
		if json.Unmarshal(frame.Body, &inner) == nil {
			data = inner
		} else {
			data = string(frame.Body)
		}
		if frame.StatusCodeValue >= 400 {
			// Qoder may wrap a retryable business error (e.g. 10605) in an
			// outer HTTP 403 envelope. Classify the nested business code before
			// falling back to the transport status, or the host treats a queued
			// model as a permission failure and won't retry it.
			if businessErr := decodeBusinessError([]byte(data)); businessErr != nil {
				return nil, businessErr
			}
			return nil, wire.NewUpstreamError(frame.StatusCodeValue, "", "Qoder stream status: "+string(frame.Body)).WithRetryable(frame.StatusCodeValue >= 500)
		}
	}
	if !json.Valid([]byte(data)) {
		return nil, nil
	}
	if businessErr := decodeBusinessError([]byte(data)); businessErr != nil {
		return nil, businessErr
	}
	return []byte(data), nil
}

// decodeBusinessError recognizes the in-stream error frame Qoder emits with an
// HTTP 200: {"error":{"code":112,"message":"..."}} or {"code":112,...}.
func decodeBusinessError(payload []byte) *streamBusinessError {
	var wrapped struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(payload, &wrapped) == nil && len(wrapped.Error) > 0 && string(wrapped.Error) != "null" {
		if business := parseBusinessError(wrapped.Error); business != nil {
			return business
		}
	}
	return parseBusinessError(payload)
}

func parseBusinessError(payload []byte) *streamBusinessError {
	var parsed struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
		Msg     string          `json:"msg"`
	}
	if json.Unmarshal(payload, &parsed) != nil {
		return nil
	}
	code := strings.TrimSpace(string(parsed.Code))
	code = strings.Trim(code, `"`)
	message := parsed.Message
	if message == "" {
		message = parsed.Msg
	}

	// Error envelopes can nest a stringified business error in `message`, for
	// example outer code 403 -> inner code 10605 (model queueing). Prefer the
	// actionable inner code over generic wrapper codes.
	if code == "" || code == "403" || code == "500" || code == "200" {
		if message != "" {
			if nested := parseBusinessError([]byte(message)); nested != nil {
				return nested
			}
		}
		// These are commonly transport-envelope codes, not actionable Qoder
		// business codes. Let decodeFrame preserve the outer HTTP status.
		if code == "403" || code == "500" || code == "200" {
			return nil
		}
	}
	if code == "" || code == "null" || code == "0" {
		return nil
	}
	var details struct {
		RetryAfterSeconds int `json:"retryAfterSeconds"`
	}
	_ = json.Unmarshal([]byte(message), &details)
	return &streamBusinessError{Code: code, Message: message, RetryAfterSeconds: details.RetryAfterSeconds}
}

// foldedMessage is the non-streaming chat.completion message built from the
// stream: concatenated content, reasoning, and tool calls.
type foldedMessage struct {
	content    strings.Builder
	reasoning  strings.Builder
	toolCalls  map[int]*toolCallAccumulator
	finish     string
	usage      json.RawMessage
	sawContent bool
}

type toolCallAccumulator struct {
	id        string
	name      string
	arguments strings.Builder
}

func (f *foldedMessage) absorb(payload []byte) {
	var event streamEvent
	if errUnmarshal := json.Unmarshal(payload, &event); errUnmarshal != nil {
		return
	}
	if len(event.Usage) > 0 && string(event.Usage) != "null" {
		f.usage = event.Usage
	}
	for _, choice := range event.Choices {
		if choice.FinishReason != "" {
			f.finish = choice.FinishReason
		}
		if len(choice.Delta) == 0 {
			continue
		}
		var delta deltaFields
		if json.Unmarshal(choice.Delta, &delta) != nil {
			continue
		}
		if delta.Content != nil && *delta.Content != "" {
			f.content.WriteString(*delta.Content)
			f.sawContent = true
		}
		if delta.ReasoningContent != nil && *delta.ReasoningContent != "" {
			f.reasoning.WriteString(*delta.ReasoningContent)
		}
		f.absorbToolCalls(delta.ToolCalls)
	}
}

// absorbToolCalls merges cumulative tool-call fragments. Upstreams either resend
// the full arguments or stream them in pieces keyed by index; both collapse to
// "keep the longest arguments seen for that index".
func (f *foldedMessage) absorbToolCalls(raw json.RawMessage) {
	if len(raw) == 0 || string(raw) == "null" {
		return
	}
	var calls []struct {
		Index    *int            `json:"index"`
		ID       string          `json:"id"`
		Type     string          `json:"type"`
		Function json.RawMessage `json:"function"`
	}
	if json.Unmarshal(raw, &calls) != nil {
		return
	}
	for i, call := range calls {
		index := i
		if call.Index != nil {
			index = *call.Index
		}
		acc := f.toolCalls[index]
		if acc == nil {
			acc = &toolCallAccumulator{}
			f.toolCalls[index] = acc
		}
		if call.ID != "" {
			acc.id = call.ID
		}
		if len(call.Function) == 0 {
			continue
		}
		var fn struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}
		if json.Unmarshal(call.Function, &fn) != nil {
			continue
		}
		if fn.Name != "" {
			acc.name = fn.Name
		}
		if fn.Arguments == "" {
			continue
		}
		current := acc.arguments.String()
		switch {
		case current == "":
			acc.arguments.WriteString(fn.Arguments)
		case fn.Arguments == current:
			// Repeated cumulative snapshot: no change.
		case strings.HasPrefix(fn.Arguments, current):
			acc.arguments.Reset()
			acc.arguments.WriteString(fn.Arguments)
		default:
			// Incremental fragment.
			acc.arguments.WriteString(fn.Arguments)
		}
	}
}

// empty reports whether the stream carried no content and no tool calls at all.
func (f *foldedMessage) empty() bool {
	return !f.sawContent && len(f.toolCalls) == 0
}

// finishReason reports the upstream finish reason, defaulting to "stop". A
// stream that produced tool calls but no explicit reason is a tool-call turn.
func (f *foldedMessage) finishReason() string {
	if f.finish != "" {
		return f.finish
	}
	if len(f.toolCalls) > 0 {
		return "tool_calls"
	}
	return "stop"
}

// message renders the assistant message object for a non-streaming response.
func (f *foldedMessage) message() map[string]any {
	message := map[string]any{"role": "assistant", "content": f.content.String()}
	if f.reasoning.Len() > 0 {
		message["reasoning_content"] = f.reasoning.String()
	}
	if calls := f.toolCallList(); len(calls) > 0 {
		message["tool_calls"] = calls
	}
	return message
}

func (f *foldedMessage) toolCallList() []any {
	if len(f.toolCalls) == 0 {
		return nil
	}
	order := make([]int, 0, len(f.toolCalls))
	for index := range f.toolCalls {
		order = append(order, index)
	}
	sortInts(order)
	calls := make([]any, 0, len(order))
	for _, index := range order {
		acc := f.toolCalls[index]
		call := map[string]any{
			"index": index,
			"type":  "function",
			"function": map[string]any{
				"name":      acc.name,
				"arguments": acc.arguments.String(),
			},
		}
		if acc.id != "" {
			call["id"] = acc.id
		}
		calls = append(calls, call)
	}
	return calls
}

func sortInts(values []int) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}
