package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/qoder-cliproxy/internal/qoder"
	"github.com/zljsdsa123/qoder-cliproxy/internal/wire"
)

const (
	cnWebsite     = "https://qoder.com.cn"
	cnOpenAPIBase = "https://openapi.qoder.com.cn"
	cnClientID    = "1c5e33e1-364d-4ce6-b02c-acaa81274a5c"
	cnRedirectURI = "qoder-work-cn://"
)

// apiBase is the Qoder CN open API origin. It is a variable so tests can point
// the login/refresh legs at a local server.
var apiBase = cnOpenAPIBase

func openAPIBase() string { return apiBase }

type loginFlow struct {
	nonce     string
	verifier  string
	machineID string
	expiresAt time.Time
}

var flows sync.Map

func StartLogin(raw []byte) ([]byte, error) {
	var req pluginapi.AuthLoginStartRequest
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
	}
	// The host advertises its global proxy-url only on Host-bearing requests.
	// Cache it here so executor calls, which carry no Host summary, can fall back.
	qoder.CacheSystemProxy(req.Host.ProxyURL)
	machineID, err := localMachineID()
	if err != nil {
		return nil, err
	}
	verifierBytes := make([]byte, 64)
	if _, err := rand.Read(verifierBytes); err != nil {
		return nil, err
	}
	verifier := base64.RawURLEncoding.EncodeToString(verifierBytes)
	digest := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(digest[:])
	nonce := qoder.NewID()
	state := qoder.NewID()
	q := url.Values{}
	q.Set("challenge", challenge)
	q.Set("challenge_method", "S256")
	q.Set("nonce", nonce)
	q.Set("redirect_uri", cnRedirectURI)
	q.Set("client_id", cnClientID)
	q.Set("machine_id", machineID)
	flows.Store(state, loginFlow{nonce: nonce, verifier: verifier, machineID: machineID, expiresAt: time.Now().Add(15 * time.Minute)})
	return json.Marshal(pluginapi.AuthLoginStartResponse{Provider: qoder.ProviderName, URL: cnWebsite + "/device/selectAccounts?" + q.Encode(), State: state, ExpiresAt: time.Now().Add(15 * time.Minute)})
}

func PollLogin(raw []byte) ([]byte, error) {
	var req pluginapi.AuthLoginPollRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	v, ok := flows.Load(strings.TrimSpace(req.State))
	if !ok {
		return nil, fmt.Errorf("unknown or expired Qoder login state")
	}
	flow := v.(loginFlow)
	if time.Now().After(flow.expiresAt) {
		flows.Delete(req.State)
		return nil, fmt.Errorf("Qoder login expired; restart login")
	}
	query := url.Values{"nonce": {flow.nonce}, "verifier": {flow.verifier}, "challenge_method": {"S256"}}
	qoder.CacheSystemProxy(req.Host.ProxyURL)
	client := qoder.JSONClient(qoder.EffectiveProxy(req.Metadata, nil))
	httpReq, err := http.NewRequest(http.MethodGet, openAPIBase()+"/api/v1/deviceToken/poll?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "QoderWork")
	resp, err := client.Do(httpReq)
	if err != nil {
		return json.Marshal(pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusPending, Message: "waiting for Qoder authorization"})
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNotFound {
		return json.Marshal(pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusPending, Message: "waiting for Qoder authorization"})
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		flows.Delete(req.State)
		return nil, wire.NewUpstreamError(resp.StatusCode, "", fmt.Sprintf("Qoder token poll returned HTTP %d", resp.StatusCode))
	}
	var token tokenResponse
	if err := json.Unmarshal(body, &token); err != nil {
		flows.Delete(req.State)
		return nil, fmt.Errorf("decode Qoder token response: %w", err)
	}
	token.normalize()
	if token.Token == "" {
		return json.Marshal(pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusPending, Message: "waiting for Qoder authorization"})
	}
	uid, name, userType, orgID, orgName := fetchUserInfo(client, token.Token)
	if uid == "" {
		uid = token.UserID
	}
	if uid == "" {
		flows.Delete(req.State)
		return nil, errors.New("Qoder authorized but returned no account id")
	}
	if token.RefreshToken == "" {
		flows.Delete(req.State)
		return nil, errors.New("Qoder authorization response has no refresh token")
	}
	cred := &qoder.Credential{AccessToken: token.Token, RefreshToken: token.RefreshToken, ExpiresAt: token.expiryAt(), UID: uid, Name: name, UserType: userType, OrganizationID: orgID, OrganizationName: orgName, MachineID: flow.machineID}
	flows.Delete(req.State)
	return json.Marshal(pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusSuccess, Auth: ToAuthData(cred)})
}

type tokenResponse struct {
	Token        string `json:"token"`
	DeviceToken  string `json:"device_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	ExpiresAt    any    `json:"expires_at"`
	UserID       string `json:"user_id"`
}

func (t *tokenResponse) normalize() {
	if t.Token == "" {
		t.Token = t.DeviceToken
	}
}

func (t tokenResponse) expiryAt() int64 {
	if raw, ok := t.ExpiresAt.(string); ok {
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			return parsed.Unix()
		}
	}
	if raw, ok := t.ExpiresAt.(float64); ok && raw > 0 {
		return int64(raw)
	}
	if t.ExpiresIn > 0 {
		return time.Now().Unix() + t.ExpiresIn/1000
	}
	return time.Now().Add(30 * 24 * time.Hour).Unix()
}

func fetchUserInfo(client *http.Client, accessToken string) (uid, name, userType, orgID, orgName string) {
	req, err := http.NewRequest(http.MethodGet, openAPIBase()+"/api/v1/userinfo", nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "QoderWork")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return
	}
	var u struct {
		ID                  string `json:"id"`
		Name                string `json:"name"`
		UserType            string `json:"user_type"`
		OrganizationID      string `json:"organization_id"`
		OrganizationIDAlt   string `json:"organizationId"`
		OrganizationName    string `json:"organization_name"`
		OrganizationNameAlt string `json:"organizationName"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u) != nil {
		return
	}
	orgID, orgName = u.OrganizationID, u.OrganizationName
	if orgID == "" {
		orgID = u.OrganizationIDAlt
	}
	if orgName == "" {
		orgName = u.OrganizationNameAlt
	}
	return u.ID, u.Name, u.UserType, orgID, orgName
}

func RefreshAuth(raw []byte) ([]byte, error) {
	var req pluginapi.AuthRefreshRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	cred, err := qoder.ParseCredential(req.StorageJSON)
	if err != nil {
		return nil, err
	}
	qoder.CacheSystemProxy(req.Host.ProxyURL)
	client := qoder.JSONClient(qoder.EffectiveProxy(req.Metadata, cred))
	payload, _ := json.Marshal(map[string]string{"refresh_token": cred.RefreshToken})
	httpReq, err := http.NewRequest(http.MethodPost, openAPIBase()+"/api/v1/deviceToken/refresh", strings.NewReader(string(payload)))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "QoderWork")
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Carry the upstream status through the envelope: the host only reads
		// envelope.Error.HTTPStatus, and 401/403 are what mark a credential as
		// needing re-login instead of silently retrying it forever.
		return nil, wire.NewUpstreamError(resp.StatusCode, "", fmt.Sprintf("Qoder token refresh returned HTTP %d: %s", resp.StatusCode, truncateBody(body))).WithRetryable(resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500)
	}
	var tokens tokenResponse
	if err := json.Unmarshal(body, &tokens); err != nil {
		return nil, err
	}
	tokens.normalize()
	if tokens.Token == "" {
		return nil, errors.New("Qoder token refresh returned no access token")
	}
	cred.AccessToken = tokens.Token
	if tokens.RefreshToken != "" {
		cred.RefreshToken = tokens.RefreshToken
	}
	cred.ExpiresAt = tokens.expiryAt()
	return wire.OKEnvelope(pluginapi.AuthRefreshResponse{Auth: ToAuthData(cred), NextRefreshAfter: time.Unix(cred.ExpiresAt-3600, 0).UTC()})
}

// ToAuthData converts a credential into the AuthData the host persists.
//
// ID stays keyed on the uid: it must be stable across re-logins so the host
// updates the existing record instead of creating a duplicate. FileName follows
// the account label (normally the email) so the auth directory is readable;
// qoder.AuthFileName owns that rule and the fallbacks.
func ToAuthData(cred *qoder.Credential) pluginapi.AuthData {
	storage, _ := json.Marshal(cred)
	id := qoder.ProviderName + "-" + cred.UID
	return pluginapi.AuthData{Provider: qoder.ProviderName, ID: id, FileName: qoder.AuthFileName(cred), Label: cred.Name, StorageJSON: storage, Metadata: map[string]any{"type": qoder.ProviderName, "access_token": cred.AccessToken, "refresh_token": cred.RefreshToken, "expires_at": cred.ExpiresAt, "refresh_interval_seconds": 3600}}
}

func localMachineID() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(home, ".qoder-cn", ".auth", "machine_id")
	if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) != "" {
		return strings.TrimSpace(string(b)), nil
	}
	id := qoder.NewID()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(id), 0600); err != nil {
		return "", err
	}
	return id, nil
}
