package openapiwebhook

import "testing"

func TestSignVerifyAndHash(t *testing.T) {
	secret := "plaintext-secret"
	body := []byte(`{"event_id":"message.created:1"}`)
	hash := HashSecret(secret)
	sig := SignaturePrefix + Sign(hash, body)
	if !VerifySignature(secret, body, sig) {
		t.Fatal("valid signature rejected")
	}
	if !VerifySignatureWithSecretHash(hash, body, sig) {
		t.Fatal("hash-based verify rejected")
	}
	if VerifySignature("wrong", body, sig) {
		t.Fatal("wrong secret accepted")
	}
	if VerifySignature(secret, []byte(`changed`), sig) {
		t.Fatal("tampered body accepted")
	}
	if VerifySignatureWithSecretHash("", body, sig) {
		t.Fatal("empty hash accepted")
	}
}
