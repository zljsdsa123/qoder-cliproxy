package qoder

import (
	"net/http"
	"testing"
)

func TestEffectiveProxyPrecedence(t *testing.T) {
	t.Cleanup(func() { CacheSystemProxy("") })
	CacheSystemProxy("socks5://system:1080")

	cred := &Credential{ProxyURL: "http://credential:8080"}

	if got := EffectiveProxy(map[string]any{"proxy_url": "http://meta:9090"}, cred); got != "http://meta:9090" {
		t.Fatalf("metadata proxy = %q", got)
	}
	if got := EffectiveProxy(nil, cred); got != "http://credential:8080" {
		t.Fatalf("credential proxy = %q", got)
	}
	if got := EffectiveProxy(nil, &Credential{}); got != "socks5://system:1080" {
		t.Fatalf("system proxy fallback = %q", got)
	}
	if got := EffectiveProxy(nil, nil); got != "socks5://system:1080" {
		t.Fatalf("nil credential fallback = %q", got)
	}
}

func TestEffectiveProxyHonoursDirect(t *testing.T) {
	t.Cleanup(func() { CacheSystemProxy("") })
	CacheSystemProxy("http://system:1080")
	// An explicit bypass must survive the fallback chain intact.
	if got := EffectiveProxy(map[string]any{"proxy_url": "direct"}, nil); got != "direct" {
		t.Fatalf("direct override = %q", got)
	}
}

func TestTransportSupportsSOCKS5AndDirect(t *testing.T) {
	for _, proxy := range []string{"socks5://127.0.0.1:1080", "socks5h://user:pass@127.0.0.1:1080", "http://127.0.0.1:8080", "direct"} {
		if tr := Transport(proxy); tr == nil {
			t.Fatalf("Transport(%q) = nil", proxy)
		}
	}
}

func TestTransportFallsBackOnInvalidProxy(t *testing.T) {
	if tr := Transport("not-a-proxy"); tr == nil {
		t.Fatal("invalid proxy must fall back to a usable transport")
	}
}

func TestChatClientHasNoTotalTimeout(t *testing.T) {
	client := ChatClient("direct")
	if client.Timeout != 0 {
		t.Fatalf("chat client timeout = %v, want 0", client.Timeout)
	}
	jsonClient := JSONClient("direct")
	if jsonClient.Timeout != jsonTimeout {
		t.Fatalf("json client timeout = %v, want %v", jsonClient.Timeout, jsonTimeout)
	}
}

func TestJSONClientWithoutProxyIsUsable(t *testing.T) {
	var _ *http.Client = JSONClient("")
	var _ *http.Client = ChatClient("")
}
