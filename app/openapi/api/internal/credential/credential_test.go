package credential

import "testing"

func TestGenerateParseHashAndVerify(t *testing.T) {
	c, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParsePlaintext(c); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !VerifyHash(c, Hash(c)) {
		t.Fatal("verify failed")
	}
	if VerifyHash(c+"x", Hash(c)) {
		t.Fatal("tampered credential verified")
	}
	if _, err := ParsePlaintext("aim_bot_deadbeef"); err == nil {
		t.Fatal("wrong prefix accepted")
	}
}
