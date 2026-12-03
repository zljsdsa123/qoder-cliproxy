package qoder

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAllowanceSumsPlanAddOnAndSharedPool(t *testing.T) {
	usage := QuotaUsage{
		UserQuota:  &QuotaBucket{Total: 3000, Used: 2939, Remaining: 61, Unit: "credits"},
		AddOnQuota: &QuotaBucket{Total: 1000, Used: 0, Remaining: 1000},
		OrgResourcePackage: &OrgResourcePackage{
			Cap: 4000, Used: 120, Remaining: 3880, Available: true,
		},
	}
	allowance := usage.Allowance()
	if allowance.Total != 8000 || allowance.Remaining != 4941 || allowance.Used != 3059 {
		t.Fatalf("allowance = %+v", allowance)
	}
	if !allowance.Shared {
		t.Fatal("available organization pool must be counted")
	}
	if allowance.Percentage == 0 {
		t.Fatal("percentage must be derived when upstream omits it")
	}
}

func TestAllowanceIgnoresUnavailableOrUnlimitedPool(t *testing.T) {
	base := QuotaUsage{UserQuota: &QuotaBucket{Total: 100, Used: 40, Remaining: 60}}

	unavailable := base
	unavailable.OrgResourcePackage = &OrgResourcePackage{Cap: 500, Remaining: 500, Available: false}
	if got := unavailable.Allowance(); got.Total != 100 || got.Shared {
		t.Fatalf("unavailable pool counted: %+v", got)
	}

	unlimited := base
	unlimited.OrgResourcePackage = &OrgResourcePackage{Cap: -1, Remaining: 9999, Available: true}
	if got := unlimited.Allowance(); got.Total != 100 || got.Shared {
		t.Fatalf("unlimited pool counted: %+v", got)
	}
}

func TestAllowanceHandlesNeverExpiresPlaceholder(t *testing.T) {
	usage := QuotaUsage{UserQuota: &QuotaBucket{Total: 1}, ExpiresAtMs: 253402214400000}
	if !usage.Allowance().ExpiresAt.IsZero() {
		t.Fatal("the far-future placeholder must not become a reset time")
	}
	usage.ExpiresAtMs = 1893456000 // seconds form
	if usage.Allowance().ExpiresAt.IsZero() {
		t.Fatal("second-precision expiry must be accepted")
	}
}

func TestFetchQuotaUsageSendsBearerAndParses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer token-1" {
			t.Errorf("Authorization = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"userQuota":            map[string]any{"total": 3000, "used": 3000, "remaining": 0},
			"isQuotaExceeded":      true,
			"totalUsagePercentage": 100,
		})
	}))
	defer server.Close()
	SetUsageURLForTest(server.URL)
	t.Cleanup(ResetUsageURLForTest)

	usage, err := FetchQuotaUsage(&Credential{AccessToken: "token-1", UID: "u1"}, "")
	if err != nil {
		t.Fatalf("FetchQuotaUsage: %v", err)
	}
	allowance := usage.Allowance()
	if !allowance.Exceeded || allowance.Remaining != 0 || allowance.Total != 3000 {
		t.Fatalf("allowance = %+v", allowance)
	}
}

func TestFetchQuotaUsageReturnsStatusError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":403}`))
	}))
	defer server.Close()
	SetUsageURLForTest(server.URL)
	t.Cleanup(ResetUsageURLForTest)

	_, err := FetchQuotaUsage(&Credential{AccessToken: "t", UID: "u"}, "")
	statusErr, ok := err.(*StatusError)
	if !ok || statusErr.Status != http.StatusForbidden {
		t.Fatalf("err = %#v", err)
	}
}
