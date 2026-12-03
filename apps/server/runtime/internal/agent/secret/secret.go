// Package secret 使用 AES-256-GCM 加密落库凭据, 输出 iv.tag.ciphertext 三段 base64; 主密钥由 config.Load 提供且不落库.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
)

func Encrypt(key []byte, plain string) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, iv, []byte(plain), nil)
	tag := sealed[len(sealed)-gcm.Overhead():]
	data := sealed[:len(sealed)-gcm.Overhead()]
	return strings.Join([]string{
		base64.StdEncoding.EncodeToString(iv),
		base64.StdEncoding.EncodeToString(tag),
		base64.StdEncoding.EncodeToString(data),
	}, "."), nil
}

func Decrypt(key []byte, sealed string) (string, error) {
	parts := strings.Split(sealed, ".")
	if len(parts) != 3 {
		return "", errors.New("invalid sealed value")
	}
	raw := make([][]byte, 3)
	for i, p := range parts {
		b, err := base64.StdEncoding.DecodeString(p)
		if err != nil {
			return "", errors.New("invalid sealed value")
		}
		raw[i] = b
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw[0]) != gcm.NonceSize() {
		return "", errors.New("invalid sealed value")
	}
	payload := append(append([]byte{}, raw[2]...), raw[1]...)
	plain, err := gcm.Open(nil, raw[0], payload, nil)
	if err != nil {
		return "", errors.New("cannot decrypt sealed value: the secret key changed or the value is corrupted")
	}
	return string(plain), nil
}
