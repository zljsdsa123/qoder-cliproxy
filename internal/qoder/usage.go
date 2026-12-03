package qoder

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const defaultUsageURL = "https://openapi.qoder.com.cn/api/v2/quota/usage"

// usageURL is the authoritative current-cycle allowance endpoint used by the
// official client's /usage view. It is a variable so tests can redirect it.
var usageURL = defaultUsageURL

// SetUsageURLForTest redirects the quota endpoint. Tests only.
func SetUsageURLForTest(endpoint string) { usageURL = endpoint }

// ResetUsageURLForTest restores the production quota endpoint.
func ResetUsageURLForTest() { usageURL = defaultUsageURL }

// QuotaUsage mirrors the CN /api/v2/quota/usage response. Fields use both
// camelCase and snake_case upstream, so each bucket exposes the union it needs.
type QuotaUsage struct {
	UserID               string              `json:"userId"`
	UserType             string              `json:"userType"`
	UsageType            string              `json:"usageType"`
	TotalUsagePercentage float64             `json:"totalUsagePercentage"`
	IsQuotaExceeded      bool                `json:"isQuotaExceeded"`
	ExpiresAtMs          int64               `json:"expiresAt"`
	UpgradeURL           string              `json:"upgradeUrl"`
	UserQuota            *QuotaBucket        `json:"userQuota"`
	AddOnQuota           *QuotaBucket        `json:"addOnQuota,omitempty"`
	OrgResourcePackage   *OrgResourcePackage `json:"orgResourcePackage,omitempty"`
}

// QuotaBucket is one plan or add-on allowance.
type QuotaBucket struct {
	Total      float64 `json:"total"`
	Used       float64 `json:"used"`
	Remaining  float64 `json:"remaining"`
	Percentage float64 `json:"percentage"`
	Unit       string  `json:"unit"`
	DetailURL  string  `json:"detailUrl,omitempty"`
}

// OrgResourcePackage is the organization-level shared pool. It reports cap
// instead of total, and a -1 cap means unlimited.
type OrgResourcePackage struct {
	Used       float64 `json:"used"`
	Cap        float64 `json:"cap"`
	Remaining  float64 `json:"remaining"`
	Percentage float64 `json:"percentage"`
	Available  bool    `json:"available"`
	Unit       string  `json:"unit"`
}

// Allowance is the normalized aggregate used by the quota layer.
type Allowance struct {
	Remaining  float64
	Used       float64
	Total      float64
	Percentage float64 // 0..100 when known, otherwise 0
	Exceeded   bool
	Shared     bool // whether a usable organization pool was included
	ExpiresAt  time.Time
	Unit       string
}

// FetchQuotaUsage retrieves the current-cycle allowance. The endpoint accepts
// the COSY security token as a plain bearer; no request signature is required.
func FetchQuotaUsage(c *Credential, proxy string) (*QuotaUsage, error) {
	if c == nil || strings.TrimSpace(c.AccessToken) == "" {
		return nil, fmt.Errorf("qoder quota: missing access token")
	}
	req, errReq := http.NewRequest(http.MethodGet, usageURL, nil)
	if errReq != nil {
		return nil, errReq
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.AccessToken)
	req.Header.Set("User-Agent", "QoderWork")
	req.Header.Set("Cosy-Version", cosyVersion)
	req.Header.Set("Cosy-ClientType", "5")
	if c.MachineID != "" {
		req.Header.Set("Cosy-MachineID", c.MachineID)
	}
	if c.MachineToken != "" {
		req.Header.Set("Cosy-MachineToken", c.MachineToken)
	}
	if c.MachineType != "" {
		req.Header.Set("Cosy-MachineType", c.MachineType)
	}
	if c.MachineOS != "" {
		req.Header.Set("Cosy-MachineOS", c.MachineOS)
	}
	resp, errDo := JSONClient(proxy).Do(req)
	if errDo != nil {
		return nil, fmt.Errorf("qoder quota: %w", errDo)
	}
	defer resp.Body.Close()
	body, errRead := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if errRead != nil {
		return nil, errRead
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &StatusError{Status: resp.StatusCode, Message: strings.TrimSpace(string(body))}
	}
	var usage QuotaUsage
	if errUnmarshal := json.Unmarshal(body, &usage); errUnmarshal != nil {
		return nil, fmt.Errorf("qoder quota: decode response: %w", errUnmarshal)
	}
	return &usage, nil
}

// StatusError carries an upstream HTTP status out of the quota layer.
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("qoder quota: upstream HTTP %d", e.Status)
	}
	return fmt.Sprintf("qoder quota: upstream HTTP %d: %s", e.Status, e.Message)
}

// Allowance normalizes the raw usage payload. Plan and add-on buckets are
// summed; an organization pool counts only when it is available and capped.
func (u *QuotaUsage) Allowance() Allowance {
	if u == nil {
		return Allowance{}
	}
	out := Allowance{Exceeded: u.IsQuotaExceeded, Unit: "credits"}
	for _, bucket := range []*QuotaBucket{u.UserQuota, u.AddOnQuota} {
		if bucket == nil {
			continue
		}
		out.Remaining += bucket.Remaining
		out.Used += bucket.Used
		out.Total += bucket.Total
		if out.Unit == "credits" && bucket.Unit != "" {
			out.Unit = bucket.Unit
		}
	}
	if pool := u.OrgResourcePackage; pool != nil && pool.Available && pool.Cap >= 0 {
		out.Remaining += pool.Remaining
		out.Used += pool.Used
		out.Total += pool.Cap
		out.Shared = true
		if out.Unit == "credits" && pool.Unit != "" {
			out.Unit = pool.Unit
		}
	}
	switch {
	case u.TotalUsagePercentage > 0:
		out.Percentage = u.TotalUsagePercentage
	case out.Total > 0:
		out.Percentage = out.Used / out.Total * 100
	}
	if u.ExpiresAtMs > 0 {
		// Upstream reports milliseconds; tolerate seconds and drop the
		// "never expires" placeholder (9999-12-31), which healthy accounts
		// also return.
		ms := u.ExpiresAtMs
		if ms < 1e12 {
			ms *= 1000
		}
		const neverExpiresMs = 253402214400000 // 9999-12-31T00:00:00Z
		if ms < neverExpiresMs {
			out.ExpiresAt = time.UnixMilli(ms)
		}
	}
	return out
}
