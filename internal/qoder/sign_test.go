package qoder

import (
	"strings"
	"testing"
	"time"
)

func TestQoderEncodeUsesCustomAlphabet(t *testing.T) {
	got := qoderEncode([]byte("{}"))
	if got == "" || strings.ContainsAny(got, "=+/\n") {
		t.Fatalf("unexpected custom encoding %q", got)
	}
}

func TestSignUsesProvidedMachineIdentity(t *testing.T) {
	c := &Credential{AccessToken: "access", RefreshToken: "refresh", UID: "uid", MachineID: "real-machine", MachineToken: "real-token", MachineType: "desktop"}
	h, err := Sign(c, "https://gateway.qoder.com.cn/algo/api/v2/service/pro/sse/agent_chat_generation", []byte("{}"), "", time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h["Authorization"], "Bearer COSY.") {
		t.Fatalf("bad auth header: %q", h["Authorization"])
	}
	if h["Cosy-MachineID"] != c.MachineID || h["Cosy-MachineToken"] != c.MachineToken || h["Cosy-MachineType"] != c.MachineType {
		t.Fatal("signer did not preserve supplied identity")
	}
}
