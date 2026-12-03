package plugin

import (
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/qoder-cliproxy/internal/qoder"
)

type registration struct {
	SchemaVersion uint32             `json:"schema_version"`
	Metadata      pluginapi.Metadata `json:"metadata"`
	Capabilities  struct {
		ModelProvider         bool                         `json:"model_provider"`
		AuthProvider          bool                         `json:"auth_provider"`
		Executor              bool                         `json:"executor"`
		ExecutorModelScope    pluginapi.ExecutorModelScope `json:"executor_model_scope"`
		ExecutorInputFormats  []string                     `json:"executor_input_formats,omitempty"`
		ExecutorOutputFormats []string                     `json:"executor_output_formats,omitempty"`
		QuotaProvider         bool                         `json:"quota_provider"`
	} `json:"capabilities"`
}

func newRegistration() registration {
	r := registration{SchemaVersion: pluginabi.SchemaVersion, Metadata: pluginapi.Metadata{
		Name: qoder.ProviderName, Version: "0.1.0", Author: "zljsdsa123",
		GitHubRepository: "https://github.com/shuishuipingan/qoder2api-hub",
	}}
	r.Capabilities.ModelProvider = true
	r.Capabilities.AuthProvider = true
	r.Capabilities.Executor = true
	r.Capabilities.ExecutorModelScope = pluginapi.ExecutorModelScopeBoth
	r.Capabilities.ExecutorInputFormats = []string{"chat-completions"}
	r.Capabilities.ExecutorOutputFormats = []string{"chat-completions"}
	r.Capabilities.QuotaProvider = true
	return r
}

func staticModels() []pluginapi.ModelInfo {
	entries := []struct{ id, name string }{
		{"qfmodel", "Qwen3.8-Flash"},
		{"dfmodel", "DeepSeek-Flash"},
		{"gfmodel", "GLM-5.3-Flash"},
	}
	out := make([]pluginapi.ModelInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, pluginapi.ModelInfo{ID: e.id, Object: "model", OwnedBy: qoder.ProviderName,
			DisplayName: e.name, Name: e.id, SupportedGenerationMethods: []string{"chat"},
			ContextLength: 200000, MaxCompletionTokens: 8192, UserDefined: true})
	}
	return out
}
