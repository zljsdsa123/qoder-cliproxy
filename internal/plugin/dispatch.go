package plugin

import (
	"encoding/json"
	"fmt"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/qoder-cliproxy/internal/auth"
	"github.com/zljsdsa123/qoder-cliproxy/internal/executor"
	"github.com/zljsdsa123/qoder-cliproxy/internal/qoder"
	"github.com/zljsdsa123/qoder-cliproxy/internal/quota"
	"github.com/zljsdsa123/qoder-cliproxy/internal/wire"
)

type identifierResponse struct {
	Identifier string `json:"identifier"`
}

func HandleMethod(method string, request []byte) ([]byte, error) {
	switch method {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure:
		return wire.OKEnvelope(newRegistration())
	case pluginabi.MethodModelStatic, pluginabi.MethodModelForAuth:
		return wire.OKEnvelope(pluginapi.ModelResponse{Provider: qoder.ProviderName, Models: staticModels()})
	case pluginabi.MethodAuthIdentifier, pluginabi.MethodExecutorIdentifier:
		return wire.OKEnvelope(identifierResponse{Identifier: qoder.ProviderName})
	case pluginabi.MethodAuthParse:
		var req pluginapi.AuthParseRequest
		if err := json.Unmarshal(request, &req); err != nil {
			return nil, err
		}
		cred, err := qoder.ParseCredential(req.RawJSON)
		if err != nil {
			return wire.OKEnvelope(pluginapi.AuthParseResponse{Handled: false})
		}
		return wire.OKEnvelope(pluginapi.AuthParseResponse{Handled: true, Auth: auth.ToAuthData(cred)})
	case pluginabi.MethodAuthLoginStart:
		result, err := auth.StartLogin(request)
		if err != nil {
			return nil, err
		}
		return wire.OKEnvelope(json.RawMessage(result))
	case pluginabi.MethodAuthLoginPoll:
		result, err := auth.PollLogin(request)
		if err != nil {
			return nil, err
		}
		return wire.OKEnvelope(json.RawMessage(result))
	case pluginabi.MethodAuthRefresh:
		return auth.RefreshAuth(request)
	case pluginabi.MethodExecutorExecute:
		return executor.Execute(request)
	case pluginabi.MethodExecutorExecuteStream:
		return executor.ExecuteStream(request)
	case pluginabi.MethodExecutorCountTokens:
		return executor.CountTokens(request)
	case pluginabi.MethodQuotaIdentifier:
		return wire.OKEnvelope(identifierResponse{Identifier: qoder.ProviderName})
	case pluginabi.MethodQuotaDescribe:
		return quota.DescribeQuota(request)
	case pluginabi.MethodQuotaFetch:
		return quota.FetchQuota(request)
	case pluginabi.MethodQuotaReset:
		return quota.ResetQuota(request)
	default:
		return wire.ErrorEnvelope("unknown_method", fmt.Sprintf("unknown method: %s", method)), nil
	}
}
