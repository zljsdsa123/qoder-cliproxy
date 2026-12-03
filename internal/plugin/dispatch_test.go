package plugin

import (
	"encoding/json"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func call(t *testing.T, method string, request []byte) envelope {
	t.Helper()
	raw, err := HandleMethod(method, request)
	if err != nil {
		t.Fatalf("%s: HandleMethod: %v", method, err)
	}
	var env envelope
	if errUnmarshal := json.Unmarshal(raw, &env); errUnmarshal != nil {
		t.Fatalf("%s: decode envelope: %v", method, errUnmarshal)
	}
	return env
}

// parseRequest builds an auth.parse payload. RawJSON has no JSON tag in the SDK,
// so the field is marshalled through the struct rather than by hand.
func parseRequest(t *testing.T, rawJSON string) []byte {
	t.Helper()
	request, errMarshal := json.Marshal(pluginapi.AuthParseRequest{RawJSON: []byte(rawJSON)})
	if errMarshal != nil {
		t.Fatal(errMarshal)
	}
	return request
}

func TestRegisterDeclaresEveryCapability(t *testing.T) {
	for _, method := range []string{pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure} {
		env := call(t, method, nil)
		if !env.OK {
			t.Fatalf("%s failed: %+v", method, env.Error)
		}
		var reg struct {
			SchemaVersion uint32 `json:"schema_version"`
			Capabilities  struct {
				ModelProvider bool `json:"model_provider"`
				AuthProvider  bool `json:"auth_provider"`
				Executor      bool `json:"executor"`
				QuotaProvider bool `json:"quota_provider"`
			} `json:"capabilities"`
		}
		if errUnmarshal := json.Unmarshal(env.Result, &reg); errUnmarshal != nil {
			t.Fatalf("%s: decode registration: %v", method, errUnmarshal)
		}
		if reg.SchemaVersion == 0 {
			t.Fatalf("%s: schema_version is zero", method)
		}
		if !reg.Capabilities.ModelProvider || !reg.Capabilities.AuthProvider ||
			!reg.Capabilities.Executor || !reg.Capabilities.QuotaProvider {
			t.Fatalf("%s: capabilities = %+v, want all four declared", method, reg.Capabilities)
		}
	}
}

func TestModelMethodsReturnStaticCatalog(t *testing.T) {
	for _, method := range []string{pluginabi.MethodModelStatic, pluginabi.MethodModelForAuth} {
		env := call(t, method, nil)
		if !env.OK {
			t.Fatalf("%s failed: %+v", method, env.Error)
		}
		var response pluginapi.ModelResponse
		if errUnmarshal := json.Unmarshal(env.Result, &response); errUnmarshal != nil {
			t.Fatalf("%s: decode models: %v", method, errUnmarshal)
		}
		if response.Provider != "qoder" || len(response.Models) != 3 {
			t.Fatalf("%s: provider=%q models=%d", method, response.Provider, len(response.Models))
		}
	}
}

func TestIdentifierMethodsAllReportProviderKey(t *testing.T) {
	for _, method := range []string{
		pluginabi.MethodAuthIdentifier,
		pluginabi.MethodExecutorIdentifier,
		pluginabi.MethodQuotaIdentifier,
	} {
		env := call(t, method, nil)
		if !env.OK {
			t.Fatalf("%s failed: %+v", method, env.Error)
		}
		var response identifierResponse
		if errUnmarshal := json.Unmarshal(env.Result, &response); errUnmarshal != nil {
			t.Fatalf("%s: decode identifier: %v", method, errUnmarshal)
		}
		if response.Identifier != "qoder" {
			t.Fatalf("%s: identifier = %q", method, response.Identifier)
		}
	}
}

func TestAuthParseRejectsForeignCredential(t *testing.T) {
	env := call(t, pluginabi.MethodAuthParse, parseRequest(t, `{"type":"other"}`))
	if !env.OK {
		t.Fatalf("parse failed: %+v", env.Error)
	}
	var response pluginapi.AuthParseResponse
	if errUnmarshal := json.Unmarshal(env.Result, &response); errUnmarshal != nil {
		t.Fatalf("decode parse response: %v", errUnmarshal)
	}
	if response.Handled {
		t.Fatal("a credential without access_token/uid must not be handled")
	}
}

func TestAuthParseAcceptsQoderCredential(t *testing.T) {
	env := call(t, pluginabi.MethodAuthParse,
		parseRequest(t, `{"type":"qoder","access_token":"a","uid":"u1","name":"Nick"}`))
	if !env.OK {
		t.Fatalf("parse failed: %+v", env.Error)
	}
	var response pluginapi.AuthParseResponse
	if errUnmarshal := json.Unmarshal(env.Result, &response); errUnmarshal != nil {
		t.Fatalf("decode parse response: %v", errUnmarshal)
	}
	if !response.Handled {
		t.Fatal("a valid Qoder credential must be handled")
	}
	// ID stays uid-based (stable across re-logins); FileName follows the label.
	if response.Auth.ID != "qoder-u1" || response.Auth.FileName != "qoder-Nick.json" || response.Auth.Label != "Nick" {
		t.Fatalf("auth = %+v", response.Auth)
	}
	if response.Auth.Metadata["access_token"] != "a" {
		t.Fatalf("metadata must publish the token for the host refresh path: %#v", response.Auth.Metadata)
	}
}

func TestQuotaDescribeReportsProviderAndNoReset(t *testing.T) {
	env := call(t, pluginabi.MethodQuotaDescribe, nil)
	if !env.OK {
		t.Fatalf("describe failed: %+v", env.Error)
	}
	var response pluginapi.QuotaDescribeResponse
	if errUnmarshal := json.Unmarshal(env.Result, &response); errUnmarshal != nil {
		t.Fatalf("decode describe: %v", errUnmarshal)
	}
	if len(response.SupportedProviders) != 1 || response.SupportedProviders[0] != "qoder" {
		t.Fatalf("providers = %#v", response.SupportedProviders)
	}
	if response.SupportsReset {
		t.Fatal("Qoder has no reset API")
	}
}

func TestQuotaResetReportsUnsupported(t *testing.T) {
	env := call(t, pluginabi.MethodQuotaReset, nil)
	if !env.OK {
		t.Fatalf("reset failed: %+v", env.Error)
	}
	var response pluginapi.QuotaResetResponse
	if errUnmarshal := json.Unmarshal(env.Result, &response); errUnmarshal != nil {
		t.Fatalf("decode reset: %v", errUnmarshal)
	}
	if response.Success {
		t.Fatal("reset must not report success")
	}
}

func TestCountTokensRoutesLocally(t *testing.T) {
	// executor.count_tokens must never fall through to unknown_method: the host
	// would treat that as an upstream fault and rotate the credential.
	request, errMarshal := json.Marshal(pluginapi.ExecutorRequest{
		Model:   "qfmodel",
		Payload: []byte(`{"messages":[{"role":"user","content":"你好"}]}`),
	})
	if errMarshal != nil {
		t.Fatal(errMarshal)
	}
	env := call(t, pluginabi.MethodExecutorCountTokens, request)
	if !env.OK {
		t.Fatalf("count_tokens failed: %+v", env.Error)
	}
	var response pluginapi.ExecutorResponse
	if errUnmarshal := json.Unmarshal(env.Result, &response); errUnmarshal != nil {
		t.Fatalf("decode count_tokens: %v", errUnmarshal)
	}
	if len(response.Payload) == 0 {
		t.Fatal("count_tokens returned an empty payload")
	}
}

func TestUnknownMethodReportsError(t *testing.T) {
	env := call(t, "no.such.method", nil)
	if env.OK {
		t.Fatal("an unknown method must not report ok")
	}
	if env.Error == nil || env.Error.Code != "unknown_method" {
		t.Fatalf("error = %+v", env.Error)
	}
}
