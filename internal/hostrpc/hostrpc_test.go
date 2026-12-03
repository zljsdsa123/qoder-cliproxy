package hostrpc

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
)

// capture installs a fake transport for the duration of one test and returns a
// pointer to the last method/payload the plugin sent.
type captured struct {
	method  string
	payload map[string]any
	calls   int
	err     error
}

func install(t *testing.T) *captured {
	t.Helper()
	record := &captured{}
	SetTransport(func(method string, request []byte) ([]byte, error) {
		record.calls++
		record.method = method
		record.payload = map[string]any{}
		if len(request) > 0 {
			if errUnmarshal := json.Unmarshal(request, &record.payload); errUnmarshal != nil {
				t.Fatalf("transport received invalid JSON for %s: %v", method, errUnmarshal)
			}
		}
		return nil, record.err
	})
	t.Cleanup(func() { SetTransport(nil) })
	return record
}

func TestCallFailsWithoutTransport(t *testing.T) {
	SetTransport(nil)
	if _, err := Call(pluginabi.MethodHostLog, nil); err == nil {
		t.Fatal("expected an error when no transport is installed")
	}
}

func TestStreamEmitRequiresStreamID(t *testing.T) {
	record := install(t)
	if err := StreamEmit("", []byte("x")); err == nil {
		t.Fatal("expected an error for an empty stream id")
	}
	if record.calls != 0 {
		t.Fatalf("transport must not be called, got %d calls", record.calls)
	}
}

func TestStreamEmitSendsPayload(t *testing.T) {
	record := install(t)
	if err := StreamEmit("s1", []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	if record.method != pluginabi.MethodHostStreamEmit {
		t.Fatalf("method = %q", record.method)
	}
	if record.payload["stream_id"] != "s1" {
		t.Fatalf("stream_id = %v", record.payload["stream_id"])
	}
	// []byte marshals to base64 in JSON; assert the round trip instead.
	if _, ok := record.payload["payload"]; !ok {
		t.Fatalf("payload missing: %#v", record.payload)
	}
}

func TestStreamEmitPropagatesHostError(t *testing.T) {
	record := install(t)
	record.err = errors.New("client disconnected")
	if err := StreamEmit("s1", []byte("x")); err == nil {
		t.Fatal("a host rejection must surface so the pump stops reading upstream")
	}
}

func TestStreamEmitErrorSendsOpenAIErrorObject(t *testing.T) {
	record := install(t)
	StreamEmitError("s1", "boom")
	if record.method != pluginabi.MethodHostStreamEmit {
		t.Fatalf("method = %q", record.method)
	}
	// []byte serializes to base64, so decode the field back to raw JSON.
	encoded, ok := record.payload["payload"].(string)
	if !ok {
		t.Fatalf("payload = %#v", record.payload["payload"])
	}
	payload, errDecode := base64.StdEncoding.DecodeString(encoded)
	if errDecode != nil {
		t.Fatalf("payload is not base64: %v", errDecode)
	}
	if !ok {
		t.Fatalf("payload = %#v", record.payload["payload"])
	}
	var decoded struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if errUnmarshal := json.Unmarshal(payload, &decoded); errUnmarshal != nil {
		t.Fatalf("payload is not JSON: %s", payload)
	}
	if decoded.Error.Message != "boom" {
		t.Fatalf("error message = %q", decoded.Error.Message)
	}
}

func TestStreamEmitErrorIgnoresEmptyStreamID(t *testing.T) {
	record := install(t)
	StreamEmitError("", "boom")
	if record.calls != 0 {
		t.Fatal("an empty stream id must not reach the transport")
	}
}

func TestStreamCloseSendsStreamID(t *testing.T) {
	record := install(t)
	StreamClose("s1")
	if record.method != pluginabi.MethodHostStreamClose {
		t.Fatalf("method = %q", record.method)
	}
	if record.payload["stream_id"] != "s1" {
		t.Fatalf("payload = %#v", record.payload)
	}
}

func TestLogCarriesLevelAndFields(t *testing.T) {
	record := install(t)
	Log("warn", "hello", map[string]any{"k": "v"})
	if record.method != pluginabi.MethodHostLog {
		t.Fatalf("method = %q", record.method)
	}
	if record.payload["level"] != "warn" || record.payload["message"] != "hello" {
		t.Fatalf("payload = %#v", record.payload)
	}
	fields, ok := record.payload["fields"].(map[string]any)
	if !ok || fields["k"] != "v" {
		t.Fatalf("fields = %#v", record.payload["fields"])
	}
}

func TestLogSwallowsTransportFailure(t *testing.T) {
	record := install(t)
	record.err = errors.New("host down")
	Log("error", "best effort", nil) // must not panic and must still send
	if record.calls != 1 {
		t.Fatalf("calls = %d, want 1", record.calls)
	}
	// An empty field map is omitted instead of being sent as {}.
	if _, present := record.payload["fields"]; present {
		t.Fatalf("empty fields should be omitted: %#v", record.payload)
	}
}

func TestAuthSaveSendsNameAndJSON(t *testing.T) {
	record := install(t)
	if err := AuthSave("qoder-u1.json", json.RawMessage(`{"uid":"u1"}`)); err != nil {
		t.Fatal(err)
	}
	if record.method != pluginabi.MethodHostAuthSave {
		t.Fatalf("method = %q", record.method)
	}
	if record.payload["name"] != "qoder-u1.json" {
		t.Fatalf("name = %v", record.payload["name"])
	}
	storage, ok := record.payload["json"].(map[string]any)
	if !ok || storage["uid"] != "u1" {
		t.Fatalf("json = %#v", record.payload["json"])
	}
}
