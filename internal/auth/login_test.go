package auth

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/qoder-cliproxy/internal/qoder"
)

func TestToAuthDataPublishesRefreshContract(t *testing.T) {
	cred := &qoder.Credential{
		AccessToken: "at", RefreshToken: "rt", UID: "u1", Name: "Nick", ExpiresAt: 1893456000,
	}
	data := ToAuthData(cred)
	// ID is uid-based so re-logins update the same record; FileName follows the
	// account label so the auth directory stays readable.
	if data.Provider != "qoder" || data.ID != "qoder-u1" || data.FileName != "qoder-Nick.json" || data.Label != "Nick" {
		t.Fatalf("auth data = %+v", data)
	}
	// The host's refresh machinery reads Metadata only; StorageJSON is opaque.
	for _, key := range []string{"access_token", "refresh_token", "expires_at", "refresh_interval_seconds"} {
		if _, ok := data.Metadata[key]; !ok {
			t.Fatalf("metadata missing %q: %#v", key, data.Metadata)
		}
	}
	if data.Metadata["type"] != "qoder" {
		t.Fatalf("metadata type = %v", data.Metadata["type"])
	}
	var stored qoder.Credential
	if errUnmarshal := json.Unmarshal(data.StorageJSON, &stored); errUnmarshal != nil {
		t.Fatalf("storage json: %v", errUnmarshal)
	}
	if stored.RefreshToken != "rt" {
		t.Fatalf("stored credential = %+v", stored)
	}
}

func TestToAuthDataToleratesMissingUID(t *testing.T) {
	// A credential without uid still yields a deterministic (if degenerate)
	// identity instead of panicking; ParseCredential rejects it before it can
	// reach this path in production.
	data := ToAuthData(&qoder.Credential{AccessToken: "at"})
	if data.ID != "qoder-" || data.FileName != "qoder-account.json" {
		t.Fatalf("auth data = %+v", data)
	}
}

func TestStartLoginBuildsDeviceAuthorizationURL(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	raw, err := StartLogin([]byte(`{}`))
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	var response pluginapi.AuthLoginStartResponse
	if errUnmarshal := json.Unmarshal(raw, &response); errUnmarshal != nil {
		t.Fatalf("decode response: %v", errUnmarshal)
	}
	if response.Provider != "qoder" {
		t.Fatalf("provider = %q", response.Provider)
	}
	parsed, errParse := url.Parse(response.URL)
	if errParse != nil {
		t.Fatal(errParse)
	}
	if parsed.Host != "qoder.com.cn" || parsed.Path != "/device/selectAccounts" {
		t.Fatalf("url = %s", response.URL)
	}
	query := parsed.Query()
	for _, key := range []string{"challenge", "challenge_method", "nonce", "redirect_uri", "client_id", "machine_id"} {
		if query.Get(key) == "" {
			t.Errorf("url missing %s: %s", key, response.URL)
		}
	}
	if !strings.EqualFold(query.Get("challenge_method"), "S256") {
		t.Fatalf("challenge_method = %q", query.Get("challenge_method"))
	}
	if response.State == "" || response.ExpiresAt.IsZero() {
		t.Fatalf("response = %+v", response)
	}
}

func TestStartLoginReusesPersistentMachineID(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	first := startLoginMachineID(t)
	second := startLoginMachineID(t)
	if first != second {
		t.Fatalf("machine_id changed between logins: %q vs %q", first, second)
	}
}

func startLoginMachineID(t *testing.T) string {
	t.Helper()
	raw, err := StartLogin([]byte(`{}`))
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	var response pluginapi.AuthLoginStartResponse
	if json.Unmarshal(raw, &response) != nil {
		t.Fatal("decode")
	}
	parsed, errParse := url.Parse(response.URL)
	if errParse != nil {
		t.Fatal(errParse)
	}
	return parsed.Query().Get("machine_id")
}

func TestPollLoginRejectsUnknownState(t *testing.T) {
	if _, err := PollLogin([]byte(`{"state":"no-such-state"}`)); err == nil {
		t.Fatal("unknown state must be rejected")
	}
}

func TestPollLoginRejectsExpiredFlow(t *testing.T) {
	flows.Store("expired-state", loginFlow{nonce: "n", verifier: "v", expiresAt: time.Now().Add(-time.Minute)})
	t.Cleanup(func() { flows.Delete("expired-state") })
	if _, err := PollLogin([]byte(`{"state":"expired-state"}`)); err == nil {
		t.Fatal("expired flow must be rejected")
	}
	if _, stillThere := flows.Load("expired-state"); stillThere {
		t.Fatal("an expired flow must be dropped")
	}
}

func TestRefreshAuthRejectsInvalidStorage(t *testing.T) {
	if _, err := RefreshAuth([]byte(`{"storage_json":"{\"uid\":\"u\"}"}`)); err == nil {
		t.Fatal("a credential without access_token must be rejected")
	}
}
