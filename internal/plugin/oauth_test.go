package plugin

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type testEnvelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func TestOAuthLoginStartReturnsQoderAuthorizationURL(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	raw, err := HandleMethod(pluginabi.MethodAuthLoginStart, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var env testEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if !env.OK {
		t.Fatalf("login start failed: %+v", env.Error)
	}
	var response pluginapi.AuthLoginStartResponse
	if err := json.Unmarshal(env.Result, &response); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if response.Provider != "qoder" || response.URL == "" || response.State == "" {
		t.Fatalf("incomplete OAuth response: %+v", response)
	}
	u, err := url.Parse(response.URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "qoder.com.cn" || u.Path != "/device/selectAccounts" {
		t.Fatalf("unexpected Qoder authorization URL: %s", response.URL)
	}
	for _, key := range []string{"challenge", "challenge_method", "nonce", "redirect_uri", "client_id", "machine_id"} {
		if u.Query().Get(key) == "" {
			t.Errorf("authorization URL missing %s", key)
		}
	}
}
