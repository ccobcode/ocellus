package secret

import (
	"strings"
	"testing"
)

func TestEncryptDecrypt(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	sealed, err := Encrypt(key, "sk-test-123")
	if err != nil {
		t.Fatal(err)
	}
	if sealed == "sk-test-123" || strings.Contains(sealed, "sk-test-123") {
		t.Fatal("密文里出现了明文")
	}
	got, err := Decrypt(key, sealed)
	if err != nil {
		t.Fatal(err)
	}
	if got != "sk-test-123" {
		t.Fatalf("got %q", got)
	}
	if _, err := Decrypt([]byte("abcdef0123456789abcdef0123456789"), sealed); err == nil {
		t.Fatal("换了密钥仍能解密")
	}
}
