package quota

import (
	"encoding/json"
	"fmt"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/qoder-cliproxy/internal/qoder"
	"github.com/zljsdsa123/qoder-cliproxy/internal/wire"
)

// DescribeQuota reports the provider key handled by this quota provider.
func DescribeQuota([]byte) ([]byte, error) {
	return wire.OKEnvelope(pluginapi.QuotaDescribeResponse{
		SupportedProviders: []string{qoder.ProviderName},
		DisplayName:        "Qoder CN",
		SupportsReset:      false,
	})
}

// FetchQuota handles quota.fetch: it always probes upstream so the management
// panel shows the live allowance instead of the cached request-path value.
func FetchQuota(raw []byte) ([]byte, error) {
	var req pluginapi.QuotaFetchRequest
	if errUnmarshal := json.Unmarshal(raw, &req); errUnmarshal != nil {
		return nil, fmt.Errorf("quota fetch: %w", errUnmarshal)
	}
	cred, errParse := qoder.ParseCredential(req.StorageJSON)
	if errParse != nil {
		return nil, fmt.Errorf("quota fetch: %w", errParse)
	}
	proxy := qoder.EffectiveProxy(req.Metadata, cred)
	allowance, errFetch := fetchAllowance(cred, cooldownKey(req.AuthID, cred), proxy)
	if errFetch != nil {
		return nil, errFetch
	}
	return wire.OKEnvelope(quotaResponse(allowance))
}

// ResetQuota answers quota.reset. Qoder exposes no reset API.
func ResetQuota([]byte) ([]byte, error) {
	return wire.OKEnvelope(pluginapi.QuotaResetResponse{
		Success: false,
		Message: "Qoder 不支持重置额度",
	})
}

func quotaResponse(allowance qoder.Allowance) pluginapi.QuotaFetchResponse {
	unit := allowance.Unit
	if unit == "" {
		unit = "credits"
	}
	summary := []pluginapi.QuotaMetric{
		{Key: "remaining_credits", Label: "剩余额度", Value: allowance.Remaining, Unit: unit, Format: "number"},
		{Key: "used_credits", Label: "已用额度", Value: allowance.Used, Unit: unit, Format: "number"},
		{Key: "total_credits", Label: "总额度", Value: allowance.Total, Unit: unit, Format: "number"},
	}
	if allowance.Percentage > 0 {
		summary = append(summary, pluginapi.QuotaMetric{
			Key: "usage_percentage", Label: "已用比例", Value: allowance.Percentage, Unit: "%", Format: "number",
		})
	}
	response := pluginapi.QuotaFetchResponse{Summary: summary}
	if allowance.Total > 0 {
		response.Groups = []pluginapi.QuotaGroup{{
			DisplayName: "额度",
			Buckets: []pluginapi.QuotaBucket{{
				Window:            "current",
				RemainingFraction: clampFraction(allowance.Remaining / allowance.Total),
				ResetTime:         formatReset(allowance),
				Description:       "剩余额度 / 总额度",
			}},
		}}
	}
	return response
}

func clampFraction(value float64) float64 {
	switch {
	case value < 0:
		return 0
	case value > 1:
		return 1
	default:
		return value
	}
}

func formatReset(allowance qoder.Allowance) string {
	if allowance.ExpiresAt.IsZero() {
		return ""
	}
	return allowance.ExpiresAt.UTC().Format("2006-01-02T15:04:05Z")
}
