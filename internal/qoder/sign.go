package qoder

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

const cosyVersion = "1.1.75"
const customAlphabet = "_doRTgHZBKcGVjlvpC,@aFSx#DPuNJme&i*MzLOEn)sUrthbf%Y^w.(kIQyXqWA!"
const serverPublicKey = `-----BEGIN PUBLIC KEY-----
MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQDA8iMH5c02LilrsERw9t6Pv5Nc
4k6Pz1EaDicBMpdpxKduSZu5OANqUq8er4GM95omAGIOPOh+Nx0spthYA2BqGz+l
6HRkPJ7S236FZz73In/KVuLnwI8JJ2CbuJap8kvheCCZpmAWpb/cPx/3Vr/J6I17
XcW+ML9FoCI6AOvOzwIDAQAB
-----END PUBLIC KEY-----`

func qoderEncode(raw []byte) string {
	std := base64.StdEncoding.EncodeToString(raw)
	n := len(std)
	a := n / 3
	reordered := std[n-a:] + std[a:n-a] + std[:a]
	const standard = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var out strings.Builder
	for _, ch := range reordered {
		if ch == '=' {
			out.WriteByte('$')
			continue
		}
		idx := strings.IndexRune(standard, ch)
		if idx >= 0 {
			out.WriteByte(customAlphabet[idx])
		}
	}
	return out.String()
}

func compactSortedJSON(value map[string]any) ([]byte, error) {
	keys := make([]string, 0, len(value))
	for k := range value {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		vb, err := json.Marshal(value[k])
		if err != nil {
			return nil, err
		}
		b.Write(kb)
		b.WriteByte(':')
		b.Write(vb)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

func makeInfo(c *Credential, sessionKey []byte) (string, error) {
	identity := map[string]any{
		"aid": c.UID, "name": c.Name, "organization_id": c.OrganizationID,
		"organization_name": c.OrganizationName, "refresh_token": c.RefreshToken,
		"security_oauth_token": c.AccessToken, "uid": c.UID,
		"user_type": c.UserType, "yx_uid": "",
	}
	plain, err := compactSortedJSON(identity)
	if err != nil {
		return "", err
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	for i := 0; i < pad; i++ {
		plain = append(plain, byte(pad))
	}
	block, err := aes.NewCipher(sessionKey)
	if err != nil {
		return "", err
	}
	ciphertext := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, sessionKey).CryptBlocks(ciphertext, plain)
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

// Sign creates the COSY Authorization value and request headers. The request
// path is signed without the leading /algo prefix, matching the published CN
// client protocol. It uses only credential identity supplied by the account.
func Sign(c *Credential, rawURL string, body []byte, ideVersion string, now time.Time) (map[string]string, error) {
	if c == nil {
		return nil, fmt.Errorf("missing credential")
	}
	if strings.TrimSpace(c.MachineID) == "" {
		return nil, fmt.Errorf("missing Qoder machine_id; sign in through the Qoder CN OAuth flow")
	}
	keyHex := make([]byte, 16)
	if _, err := rand.Read(keyHex); err != nil {
		return nil, err
	}
	sessionKey := []byte(hex.EncodeToString(keyHex)[:16])
	pubBlock, _ := pem.Decode([]byte(serverPublicKey))
	if pubBlock == nil {
		return nil, fmt.Errorf("invalid COSY public key")
	}
	parsed, err := x509.ParsePKIXPublicKey(pubBlock.Bytes)
	if err != nil {
		return nil, err
	}
	pub, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("COSY key is not RSA")
	}
	wrapped, err := rsa.EncryptPKCS1v15(rand.Reader, pub, sessionKey)
	if err != nil {
		return nil, err
	}
	cosyKey := base64.StdEncoding.EncodeToString(wrapped)
	info, err := makeInfo(c, sessionKey)
	if err != nil {
		return nil, err
	}
	payload, err := compactSortedJSON(map[string]any{"cosyVersion": cosyVersion, "ideVersion": ideVersion, "info": info, "requestId": randomID(), "version": "v1"})
	if err != nil {
		return nil, err
	}
	payload64 := base64.StdEncoding.EncodeToString(payload)
	date := fmt.Sprint(now.Unix())
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	path := u.Path
	path = strings.TrimPrefix(path, "/algo")
	signed := payload64 + "\n" + cosyKey + "\n" + date + "\n" + string(body) + "\n" + path
	sum := md5.Sum([]byte(signed))
	headers := map[string]string{
		"Authorization": "Bearer COSY." + payload64 + "." + hex.EncodeToString(sum[:]),
		"Cosy-Key":      cosyKey, "Cosy-User": c.UID, "Cosy-Date": date,
		"Cosy-Version": cosyVersion, "Cosy-ClientType": "5",
		"Cosy-MachineID": c.MachineID,
	}
	if c.MachineToken != "" {
		headers["Cosy-MachineToken"] = c.MachineToken
	}
	if c.MachineType != "" {
		headers["Cosy-MachineType"] = c.MachineType
	}
	if c.MachineOS != "" {
		headers["Cosy-MachineOS"] = c.MachineOS
	}
	if c.Hostname != "" {
		headers["Cosy-MachineHostname"] = c.Hostname
	}
	return headers, nil
}

func NewID() string { return randomID() }

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
