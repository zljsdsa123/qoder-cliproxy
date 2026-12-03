package qoder

import "testing"

func TestParseCredentialRequiresAccountTokenAndUID(t *testing.T) {
	valid := []byte(`{"access_token":"a","uid":"u","machine_id":"m"}`)
	if _, err := ParseCredential(valid); err != nil {
		t.Fatalf("valid credential rejected: %v", err)
	}
	if _, err := ParseCredential([]byte(`{"uid":"u"}`)); err == nil {
		t.Fatal("expected missing access token to be rejected")
	}
}
