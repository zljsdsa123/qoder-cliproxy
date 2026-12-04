package executor

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testStreamResponse(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
}

func queuedSSE(retryAfter int) string {
	innerDetail := `{"retryAfterSeconds":` + strconv.Itoa(retryAfter) + `,"isQueued":true}`
	inner, _ := json.Marshal(map[string]any{
		"code":    "10605",
		"message": innerDetail,
	})
	outer, _ := json.Marshal(map[string]any{
		"code":    "403",
		"message": string(inner),
	})
	frame, _ := json.Marshal(map[string]any{
		"body":            string(outer),
		"statusCodeValue": http.StatusForbidden,
	})
	return "data: " + string(frame) + "\n\ndata: [DONE]\n\n"
}

func TestScanWithQueueRetryWaitsAndRecovers(t *testing.T) {
	first := testStreamResponse(queuedSSE(30))
	calls := 0
	open := func() (*http.Response, error) {
		calls++
		return testStreamResponse(strings.Join([]string{
			`data: {"choices":[{"delta":{"content":"recovered"}}]}`,
			`data: [DONE]`,
			"",
		}, "\n\n")), nil
	}
	var waited []time.Duration
	runtime := queueRetryRuntime{
		sleep:  func(d time.Duration) { waited = append(waited, d) },
		jitter: func() time.Duration { return time.Second },
	}
	state := &queueRetryState{}
	folded, err := scanWithQueueRetry(first, open, state, runtime, nil, nil, nil, nil, "auth-queue")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(waited) != 1 || waited[0] != 31*time.Second {
		t.Fatalf("calls=%d waits=%v, want one 31s retry", calls, waited)
	}
	if got := folded.message()["content"]; got != "recovered" {
		t.Fatalf("content = %v, want recovered", got)
	}
}

func TestScanWithQueueRetryDoesNotReplayAfterDownstreamOutput(t *testing.T) {
	first := testStreamResponse(strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"already sent"}}]}`,
		queuedSSE(30),
	}, "\n\n"))
	calls := 0
	open := func() (*http.Response, error) {
		calls++
		return testStreamResponse("data: [DONE]\n\n"), nil
	}
	emitted := false
	_, err := scanWithQueueRetry(first, open, &queueRetryState{}, queueRetryRuntime{
		sleep:  func(time.Duration) {},
		jitter: func() time.Duration { return 0 },
	}, func([]byte) error {
		emitted = true
		return nil
	}, func() bool { return emitted }, nil, nil, "auth-queue")
	if err == nil {
		t.Fatal("expected the queue error after a downstream chunk")
	}
	if calls != 0 {
		t.Fatalf("retried %d times after output was emitted", calls)
	}
}

func TestQueueRetryStopsAtRoundAndWaitCaps(t *testing.T) {
	business := &streamBusinessError{Code: "10605", RetryAfterSeconds: 30}
	state := &queueRetryState{}
	runtime := queueRetryRuntime{sleep: func(time.Duration) {}, jitter: func() time.Duration { return 0 }}
	for i := 0; i < queueRetryMaxRounds; i++ {
		if !state.wait(business, runtime) {
			t.Fatalf("round %d was unexpectedly rejected", i+1)
		}
	}
	if state.wait(business, runtime) {
		t.Fatal("allowed more than the configured queue retry rounds")
	}
	if (&queueRetryState{waited: queueRetryMaxWait - time.Second}).wait(business, runtime) {
		t.Fatal("allowed a retry beyond the total wait cap")
	}
}
