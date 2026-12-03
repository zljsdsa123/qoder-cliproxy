package qoder

import (
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/proxyutil"
)

// Outbound proxy policy.
//
// The CPA host exposes a global "system proxy" (proxy-url) only on requests that
// carry a Host summary (auth.parse / auth.login.* / auth.refresh). Executor
// calls do not, so the last value seen is cached here and used as a fallback.
//
// The effective proxy for one outbound call is resolved as:
//
//  1. per-credential proxy_url carried in host metadata (highest priority)
//  2. proxy_url stored at the top level of the credential file
//  3. the process-wide system proxy captured from a Host-bearing request
//  4. empty -> inherit the environment / direct (host proxyutil ModeInherit)
//
// "direct"/"none" explicitly bypasses global and environment proxies. The
// transport itself comes from CPA's sdk/proxyutil, so socks5, socks5h, http and
// https behave exactly like every other host egress path.

var (
	systemProxyMu sync.RWMutex
	systemProxy   string
)

// CacheSystemProxy records the system proxy advertised by a Host-bearing
// request. An empty value is recorded too: the host may have cleared proxy-url.
func CacheSystemProxy(p string) {
	systemProxyMu.Lock()
	systemProxy = strings.TrimSpace(p)
	systemProxyMu.Unlock()
}

// SystemProxy returns the most recently captured system proxy.
func SystemProxy() string {
	systemProxyMu.RLock()
	defer systemProxyMu.RUnlock()
	return systemProxy
}

const (
	// chatHeaderTimeout bounds only the first byte of a streaming response; the
	// stream itself has no total timeout so long generations are never cut.
	chatHeaderTimeout = 120 * time.Second
	// jsonTimeout bounds short OAuth/billing JSON calls.
	jsonTimeout = 120 * time.Second
)

var (
	transportMu sync.Mutex
	// Transports are cached per (proxy, kind): JSON and SSE have different
	// first-byte requirements, so they keep separate connection pools.
	jsonTransports = map[string]http.RoundTripper{}
	chatTransports = map[string]http.RoundTripper{}

	// defaultTransport is used when no proxy is configured, so the plugin does
	// not allocate a fresh pool per call. Tests may swap it.
	defaultMu        sync.Mutex
	defaultTransport http.RoundTripper
)

// SetDefaultTransportForTest swaps the no-proxy transport. Tests only.
func SetDefaultTransportForTest(rt http.RoundTripper) {
	defaultMu.Lock()
	defaultTransport = rt
	defaultMu.Unlock()
}

// ResetDefaultTransportForTest restores the pooled default transport.
func ResetDefaultTransportForTest() {
	defaultMu.Lock()
	defaultTransport = nil
	defaultMu.Unlock()
}

func noProxyTransport(chat bool) http.RoundTripper {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultTransport != nil {
		return defaultTransport
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if chat {
		tr.ResponseHeaderTimeout = chatHeaderTimeout
	}
	return tr
}

// Transport returns the connection pool for proxy. An empty proxy keeps the
// process default (environment proxies still apply), matching the host's
// ModeInherit semantics.
func Transport(proxy string) http.RoundTripper {
	if strings.TrimSpace(proxy) == "" {
		return noProxyTransport(false)
	}
	return transportFor(proxy, false)
}

// JSONClient returns the client used for short JSON calls (login, refresh).
func JSONClient(proxy string) *http.Client {
	if strings.TrimSpace(proxy) == "" {
		return &http.Client{Timeout: jsonTimeout, Transport: noProxyTransport(false)}
	}
	return &http.Client{Timeout: jsonTimeout, Transport: transportFor(proxy, false)}
}

// ChatClient returns the streaming client: no total timeout, first-byte
// timeout only.
func ChatClient(proxy string) *http.Client {
	if strings.TrimSpace(proxy) == "" {
		return &http.Client{Transport: noProxyTransport(true)}
	}
	return &http.Client{Transport: transportFor(proxy, true)}
}

// transportFor returns the cached pool for (proxy, kind). An invalid or
// unsupported proxy falls back to the default transport and logs a warning: a
// bad proxy setting must not take every request down.
func transportFor(proxy string, chat bool) http.RoundTripper {
	cache := jsonTransports
	if chat {
		cache = chatTransports
	}

	transportMu.Lock()
	defer transportMu.Unlock()
	if tr := cache[proxy]; tr != nil {
		return tr
	}
	tr, errBuild := buildProxyTransport(proxy, chat)
	if errBuild != nil {
		log.Printf("qoder: invalid proxy %q, falling back to direct: %v", proxyutil.Redact(proxy), errBuild)
		return noProxyTransport(chat)
	}
	cache[proxy] = tr
	return tr
}

func buildProxyTransport(proxy string, chat bool) (http.RoundTripper, error) {
	tr, _, errBuild := proxyutil.BuildHTTPTransport(proxy)
	if errBuild != nil {
		return nil, errBuild
	}
	if tr == nil {
		// Unreachable for a non-empty proxy; keep the invariant explicit.
		return nil, errBuildProxyEmpty{proxy}
	}
	if chat && tr.ResponseHeaderTimeout == 0 {
		tr.ResponseHeaderTimeout = chatHeaderTimeout
	}
	return tr, nil
}

type errBuildProxyEmpty struct{ proxy string }

func (e errBuildProxyEmpty) Error() string { return "proxy " + e.proxy + " built an empty transport" }

// MetaProxy reads the per-credential proxy_url from host metadata.
func MetaProxy(meta map[string]any) string {
	if v, ok := meta["proxy_url"].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// EffectiveProxy resolves the proxy for one outbound call: host metadata ->
// credential file -> cached system proxy. Any non-empty value (including
// "direct"/"none") wins; empty means inherit.
func EffectiveProxy(meta map[string]any, c *Credential) string {
	if p := MetaProxy(meta); p != "" {
		return p
	}
	if c != nil {
		if p := strings.TrimSpace(c.ProxyURL); p != "" {
			return p
		}
	}
	return SystemProxy()
}
