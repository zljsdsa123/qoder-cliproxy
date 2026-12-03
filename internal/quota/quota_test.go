package quota

import (
	"errors"
	"net/http"
	"testing"

	"github.com/zljsdsa123/qoder-cliproxy/internal/qoder"
	"github.com/zljsdsa123/qoder-cliproxy/internal/wire"
)

func credential(uid string) *qoder.Credential { return &qoder.Credential{UID: uid} }

func TestClassifyQuotaCodesBecome429(t *testing.T) {
	for _, code := range []string{"110", "112", "113", "114", "119", "122", "6004"} {
		authID := "auth-" + code
		t.Cleanup(func() { resetState(authID) })

		err := Classify(http.StatusForbidden, `{"code":"`+code+`","message":"limited"}`, credential("u"), authID)
		var upstream *wire.UpstreamError
		if !errors.As(err, &upstream) || upstream.Status != http.StatusTooManyRequests {
			t.Fatalf("code %s: err = %#v, want 429", code, err)
		}
		if remaining, cooling := Cooldown(authID); !cooling || remaining <= 0 {
			t.Fatalf("code %s: credential was not cooled down", code)
		}
	}
}

func TestClassifyDeadSessionBecomes401(t *testing.T) {
	authID := "auth-dead"
	t.Cleanup(func() { resetState(authID) })

	err := Classify(0, `{"code":105,"message":"login expired"}`, credential("u"), authID)
	var upstream *wire.UpstreamError
	if !errors.As(err, &upstream) || upstream.Status != http.StatusUnauthorized {
		t.Fatalf("err = %#v, want 401", err)
	}
	if _, cooling := Cooldown(authID); cooling {
		t.Fatal("a dead session must not start a quota cooldown")
	}
}

func TestClassifyQueueIsRetryableButNotCooldown(t *testing.T) {
	authID := "auth-queue"
	t.Cleanup(func() { resetState(authID) })

	// Queueing can embed the words "credit exhausted", which must not win.
	err := Classify(http.StatusForbidden, `{"code":10605,"message":"credit exhausted while queued"}`, credential("u"), authID)
	var upstream *wire.UpstreamError
	if !errors.As(err, &upstream) || upstream.Status != http.StatusTooManyRequests || !upstream.Retryable {
		t.Fatalf("err = %#v, want retryable 429", err)
	}
	if _, cooling := Cooldown(authID); cooling {
		t.Fatal("queueing must not trigger the quota cooldown")
	}
}

func TestClassifyNestedBusinessCode(t *testing.T) {
	authID := "auth-nested"
	t.Cleanup(func() { resetState(authID) })

	body := `{"code":"403","message":"{\"code\":\"112\",\"pricingUrl\":\"https://qoder.com.cn/pricing\"}"}`
	err := Classify(http.StatusForbidden, body, credential("u"), authID)
	var upstream *wire.UpstreamError
	if !errors.As(err, &upstream) || upstream.Status != http.StatusTooManyRequests {
		t.Fatalf("err = %#v, want the nested quota code to win over the envelope 403", err)
	}
}

func TestClassifyPreservesUnknownStatus(t *testing.T) {
	err := Classify(http.StatusBadRequest, `{"code":406,"message":"sensitive content"}`, credential("u"), "auth-406")
	var upstream *wire.UpstreamError
	if !errors.As(err, &upstream) || upstream.Status != http.StatusBadRequest || upstream.Retryable {
		t.Fatalf("err = %#v", err)
	}
}

func TestGateBlocksCoolingCredential(t *testing.T) {
	authID := "auth-gate"
	t.Cleanup(func() { resetState(authID) })
	NoteExhausted(authID)

	if err := Gate(credential("u"), authID, ""); err == nil {
		t.Fatal("a cooled-down credential must be gated")
	}
}

func TestGateFailsOpenWithoutCache(t *testing.T) {
	if err := Gate(credential("fresh"), "auth-fresh", ""); err != nil {
		t.Fatalf("an unprobed credential must pass: %v", err)
	}
}

func TestClassifyStreamReportsUpstreamError(t *testing.T) {
	authID := "auth-stream"
	t.Cleanup(func() { resetState(authID) })

	err := ClassifyStream(credential("u"), authID, "112", "quota exhausted")
	var upstream *wire.UpstreamError
	if !errors.As(err, &upstream) || upstream.Status != http.StatusTooManyRequests {
		t.Fatalf("err = %#v, want 429", err)
	}
}

func resetState(authID string) {
	stateMu.Lock()
	delete(cooldowns, authID)
	delete(cache, authID)
	stateMu.Unlock()
}
