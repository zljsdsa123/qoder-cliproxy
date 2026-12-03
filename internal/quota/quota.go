package quota

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zljsdsa123/qoder-cliproxy/internal/qoder"
	"github.com/zljsdsa123/qoder-cliproxy/internal/wire"
)

// Quota and error classification for Qoder CN.
//
// Qoder reports allowance exhaustion inside the SSE stream with HTTP 200 and a
// business code, so the status alone is not a reliable signal. The codes below
// are the ones observed against the CN upstream:
//
//	105      session/login invalid (re-login required)      -> 401
//	10605    model queueing, NOT an error (retry later)     -> 429 retryable
//	110      daily usage limit reached                      -> 429 quota
//	112/113  credits / quota exhausted                      -> 429 quota
//	114-118  trial or allowance family exhausted            -> 429 quota
//	119      free quota for the selected model exhausted    -> 429 quota
//	122      billing group limit reached                    -> 429 quota
//
// Per-credential health and cached allowance are kept in memory; the host's
// cooldown is driven by the status we return.

const (
	cooldownExhausted = 30 * time.Minute
	cooldownRateLimit = 1 * time.Hour
	quotaTTL          = 6 * time.Hour
)

// reason classifies an upstream failure.
type reason int

const (
	reasonOther reason = iota
	reasonQueue
	reasonQuota
	reasonAuth
	reasonRate
)

var (
	stateMu   sync.Mutex
	cooldowns = map[string]time.Time{} // auth id -> retry-after
	cache     = map[string]cachedQuota{}
)

type cachedQuota struct {
	allowance qoder.Allowance
	at        time.Time
}

// cooldownKey prefers the host auth id, falling back to uid so a credential
// keeps its cooldown even when the host id changes between scans.
func cooldownKey(authID string, c *qoder.Credential) string {
	if key := strings.TrimSpace(authID); key != "" {
		return key
	}
	if c != nil {
		return "uid:" + strings.TrimSpace(c.UID)
	}
	return ""
}

// Cooldown reports the remaining cooldown for a credential, if any.
func Cooldown(key string) (time.Duration, bool) {
	if key == "" {
		return 0, false
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	until, ok := cooldowns[key]
	if !ok {
		return 0, false
	}
	remaining := time.Until(until)
	if remaining <= 0 {
		delete(cooldowns, key)
		return 0, false
	}
	return remaining, true
}

// NoteExhausted starts the allowance cooldown for one credential.
func NoteExhausted(key string) {
	if key == "" {
		return
	}
	stateMu.Lock()
	cooldowns[key] = time.Now().Add(cooldownExhausted)
	stateMu.Unlock()
}

func noteCooldown(key string, d time.Duration) {
	if key == "" {
		return
	}
	stateMu.Lock()
	if until := time.Now().Add(d); until.After(cooldowns[key]) {
		cooldowns[key] = until
	}
	stateMu.Unlock()
}

// cachedAllowance returns the cached allowance when it is still fresh.
func cachedAllowance(key string) (qoder.Allowance, bool) {
	if key == "" {
		return qoder.Allowance{}, false
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	entry, ok := cache[key]
	if !ok || time.Since(entry.at) > quotaTTL {
		return qoder.Allowance{}, false
	}
	return entry.allowance, true
}

func storeAllowance(key string, allowance qoder.Allowance) {
	if key == "" {
		return
	}
	stateMu.Lock()
	cache[key] = cachedQuota{allowance: allowance, at: time.Now()}
	stateMu.Unlock()
}

// fetchAllowance probes upstream (bypassing the cache) and records the result.
func fetchAllowance(c *qoder.Credential, key, proxy string) (qoder.Allowance, error) {
	usage, errFetch := qoder.FetchQuotaUsage(c, proxy)
	if errFetch != nil {
		return qoder.Allowance{}, errFetch
	}
	allowance := usage.Allowance()
	storeAllowance(key, allowance)
	return allowance, nil
}

// Gate blocks a request when the credential is cooling down or its cached
// allowance is already exhausted. Probe failures fail open: the upstream is the
// authority, and an unreachable billing endpoint must not stop traffic.
func Gate(c *qoder.Credential, authID string, proxy string) error {
	key := cooldownKey(authID, c)
	if remaining, cooling := Cooldown(key); cooling {
		return wire.NewUpstreamError(http.StatusTooManyRequests, "cooldown",
			"qoder: credential cooling down, retry in "+remaining.Round(time.Second).String())
	}
	if allowance, ok := cachedAllowance(key); ok && allowance.Remaining <= 0 && allowance.Total > 0 {
		NoteExhausted(key)
		return wire.NewUpstreamError(http.StatusTooManyRequests, "credits_exhausted",
			"qoder: credits exhausted; credential cooled down for "+cooldownExhausted.String())
	}
	return nil
}

// afterFailure classifies the string an upstream returned and updates local
// state. It returns nil when the failure is not quota/auth related.
func classifyUpstream(status int, body string, c *qoder.Credential, key string) error {
	code := extractBusinessCode(body)
	reason := classify(status, code, body)
	switch reason {
	case reasonAuth:
		// 105 / 401: the credential is dead; let the host refresh or drop it.
		return wire.NewUpstreamError(http.StatusUnauthorized, code, "qoder: session invalid: "+truncate(body))
	case reasonQuota:
		noteCooldown(key, cooldownExhausted)
		// Report 429 so the host rotates the credential instead of retrying it.
		return wire.NewUpstreamError(http.StatusTooManyRequests, firstNonEmpty(code, "credits_exhausted"),
			"qoder: credits or quota exhausted: "+truncate(body))
	case reasonRate:
		noteCooldown(key, cooldownRateLimit)
		return wire.NewUpstreamError(http.StatusTooManyRequests, firstNonEmpty(code, "rate_limited"),
			"qoder: rate limited: "+truncate(body)).WithRetryable(true)
	case reasonQueue:
		return wire.NewUpstreamError(http.StatusTooManyRequests, "queued",
			"qoder: model queued, retry later: "+truncate(body)).WithRetryable(true)
	}
	if status >= 400 {
		errUpstream := wire.NewUpstreamError(status, code, "qoder: upstream "+strconv.Itoa(status)+": "+truncate(body))
		if status == http.StatusTooManyRequests {
			noteCooldown(key, cooldownRateLimit)
		}
		return errUpstream.WithRetryable(status == http.StatusRequestTimeout || status >= 500)
	}
	return nil
}

// Classify maps an upstream HTTP failure (non-streaming path) onto a
// status-carrying error and updates local credential state.
func Classify(status int, body string, c *qoder.Credential, authID string) error {
	return classifyUpstream(status, body, c, cooldownKey(authID, c))
}

// ClassifyStream handles a business error that arrived inside the SSE stream:
// the HTTP status was already 200, so everything is decided by the code.
func ClassifyStream(c *qoder.Credential, authID, code, message string) error {
	key := cooldownKey(authID, c)
	body := message
	if code != "" && !strings.Contains(message, code) {
		body = code + ": " + message
	}
	// The code is known here, so classify it directly rather than relying on
	// text extraction, which would treat the "0" status as "no status".
	reason := classify(0, code, body)
	switch reason {
	case reasonAuth:
		return wire.NewUpstreamError(http.StatusUnauthorized, code, "qoder: session invalid: "+truncate(body))
	case reasonQuota:
		noteCooldown(key, cooldownExhausted)
		return wire.NewUpstreamError(http.StatusTooManyRequests, firstNonEmpty(code, "credits_exhausted"),
			"qoder: credits or quota exhausted: "+truncate(body))
	case reasonRate:
		noteCooldown(key, cooldownRateLimit)
		return wire.NewUpstreamError(http.StatusTooManyRequests, firstNonEmpty(code, "rate_limited"),
			"qoder: rate limited: "+truncate(body)).WithRetryable(true)
	case reasonQueue:
		return wire.NewUpstreamError(http.StatusTooManyRequests, "queued",
			"qoder: model queued, retry later: "+truncate(body)).WithRetryable(true)
	}
	if errClassify := classifyUpstream(0, body, c, key); errClassify != nil {
		return errClassify
	}
	// No classification matched, but the stream did report an error.
	return wire.NewUpstreamError(http.StatusBadGateway, code, "qoder: upstream stream error: "+truncate(message))
}

// quotaCodes lists business codes that mean "allowance exhausted".
var quotaCodes = map[string]struct{}{
	"110": {}, "112": {}, "113": {}, "114": {}, "115": {}, "116": {},
	"117": {}, "118": {}, "119": {}, "122": {}, "402": {}, "6004": {},
}

func classify(status int, code, body string) reason {
	code = strings.TrimSpace(code)
	switch code {
	case "105":
		return reasonAuth
	case "10605":
		return reasonQueue
	}
	if _, ok := quotaCodes[code]; ok {
		return reasonQuota
	}
	if status == http.StatusUnauthorized {
		return reasonAuth
	}
	// HTTP 403 without a business code is a dead session; with a quota code the
	// quota branch above already won.
	if status == http.StatusForbidden {
		return reasonAuth
	}
	if status == http.StatusPaymentRequired {
		return reasonQuota
	}
	if status == http.StatusTooManyRequests {
		return reasonRate
	}
	return reasonOther
}

// extractBusinessCode pulls the numeric business code out of an upstream body.
// It accepts the observed shapes: {"code":112}, {"code":"112"}, and a nested
// string body such as {"code":"403","message":"{\"code\":\"112\"}"}.
func extractBusinessCode(body string) string {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return ""
	}
	var top struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
	}
	if json.Unmarshal([]byte(trimmed), &top) != nil {
		return ""
	}
	if code := normalizeCode(top.Code); code != "" {
		// A string message may itself carry the real business code.
		if nested := extractBusinessCode(top.Message); nested != "" {
			if code == "403" || code == "500" || code == "200" {
				return nested
			}
		}
		return code
	}
	if nested := extractBusinessCode(top.Message); nested != "" {
		return nested
	}
	return ""
}

func normalizeCode(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var asString string
	if json.Unmarshal(raw, &asString) == nil {
		return strings.TrimSpace(asString)
	}
	var asNumber json.Number
	if json.Unmarshal(raw, &asNumber) == nil {
		return asNumber.String()
	}
	return ""
}

func truncate(body string) string {
	compact := strings.Join(strings.Fields(body), " ")
	const limit = 300
	if len(compact) > limit {
		return compact[:limit] + "..."
	}
	return compact
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
