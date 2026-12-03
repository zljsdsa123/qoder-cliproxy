package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/qoder-cliproxy/internal/qoder"
	"github.com/zljsdsa123/qoder-cliproxy/internal/wire"
)

// pointAPIAtServer redirects the Qoder open API base at a local test server.
func pointAPIAtServer(t *testing.T, serverURL string) {
	t.Helper()
	previous := apiBase
	apiBase = serverURL
	t.Cleanup(func() { apiBase = previous })
}

// refreshRequest builds an auth.refresh payload.
func refreshRequest(t *testing.T) []byte {
	t.Helper()
	storage, err := json.Marshal(&qoder.Credential{AccessToken: "old", RefreshToken: "refresh-1", UID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(pluginapi.AuthRefreshRequest{
		AuthID:      "qoder-u1",
		StorageJSON: storage,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRefreshAuthCarriesUpstreamStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"refresh token revoked"}`))
	}))
	defer server.Close()
	pointAPIAtServer(t, server.URL)

	_, err := RefreshAuth(refreshRequest(t))
	var upstream *wire.UpstreamError
	if !errors.As(err, &upstream) {
		t.Fatalf("err = %v, want *wire.UpstreamError so the host sees HTTP status", err)
	}
	if upstream.Status != http.StatusUnauthorized || upstream.Retryable {
		t.Fatalf("status=%d retryable=%t, want 401 not retryable", upstream.Status, upstream.Retryable)
	}
}

func TestRefreshAuthMarksServerErrorsRetryable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()
	pointAPIAtServer(t, server.URL)

	_, err := RefreshAuth(refreshRequest(t))
	var upstream *wire.UpstreamError
	if !errors.As(err, &upstream) || upstream.Status != http.StatusBadGateway {
		t.Fatalf("err = %#v", err)
	}
	if !upstream.Retryable {
		t.Fatal("5xx refresh failure must be retryable")
	}
}

func TestRefreshAuthRefreshesTokens(t *testing.T) {
	var sawBody map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&sawBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"new","refresh_token":"refresh-2","expires_in":7200000}`))
	}))
	defer server.Close()
	pointAPIAtServer(t, server.URL)

	out, err := RefreshAuth(refreshRequest(t))
	if err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	if sawBody["refresh_token"] != "refresh-1" {
		t.Fatalf("upstream saw refresh_token=%q", sawBody["refresh_token"])
	}
	var envelope struct {
		OK     bool                          `json:"ok"`
		Result pluginapi.AuthRefreshResponse `json:"result"`
	}
	if errUnmarshal := json.Unmarshal(out, &envelope); errUnmarshal != nil || !envelope.OK {
		t.Fatalf("envelope = %s", out)
	}
	if envelope.Result.Auth.Metadata["access_token"] != "new" {
		t.Fatalf("refreshed auth = %#v", envelope.Result.Auth.Metadata)
	}
}

func TestTruncateBodyCollapsesWhitespace(t *testing.T) {
	if got := truncateBody([]byte("  a\n\tb  ")); got != "a b" {
		t.Fatalf("got %q", got)
	}
	long := make([]byte, 1000)
	for i := range long {
		long[i] = 'x'
	}
	if got := truncateBody(long); len(got) != 403 {
		t.Fatalf("long body length = %d, want 403", len(got))
	}
}
