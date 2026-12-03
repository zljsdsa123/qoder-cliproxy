package qoder

import (
	"encoding/json"
	"errors"
	"strings"
)

// Credential is the minimal import format accepted by the first CN-only plugin.
// Identity fields are required as supplied by the account owner; the plugin does
// not invent device, organization, or client identity values.
type Credential struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	UID              string `json:"uid"`
	Name             string `json:"name"`
	OrganizationID   string `json:"organization_id"`
	OrganizationName string `json:"organization_name"`
	UserType         string `json:"user_type"`
	MachineID        string `json:"machine_id"`
	MachineToken     string `json:"machine_token"`
	MachineType      string `json:"machine_type"`
	MachineOS        string `json:"machine_os"`
	Hostname         string `json:"machine_hostname"`
	ProxyURL         string `json:"proxy_url,omitempty"`
	ExpiresAt        int64  `json:"expires_at,omitempty"`
}

func ParseCredential(raw []byte) (*Credential, error) {
	var c Credential
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, errors.New("empty credential")
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if strings.TrimSpace(c.AccessToken) == "" || strings.TrimSpace(c.UID) == "" {
		return nil, errors.New("credential requires access_token and uid")
	}
	return &c, nil
}
