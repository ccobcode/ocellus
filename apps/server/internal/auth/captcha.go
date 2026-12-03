package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"math/big"
	"strings"
	"sync"
	"time"
)

const (
	captchaLength   = 4
	captchaTTL      = 2 * time.Minute
	captchaAlphabet = "23456789ABCDEFGHJKMNPQRSTUWXYZ"
	captchaMaxSpent = 200000
	captchaExpLen   = 8
	captchaNonceLen = 12
)

// CaptchaStore 以 AES-GCM 签发无状态登录图形验证码, 每个编号仅可核对一次.
type CaptchaStore struct {
	aead cipher.AEAD
	now  func() time.Time

	mu    sync.Mutex
	spent map[string]time.Time
	swept time.Time
}

func NewCaptchaStore() *CaptchaStore {
	block, err := aes.NewCipher(randomBytes(32))
	if err != nil {
		panic(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return &CaptchaStore{aead: aead, now: time.Now, spent: map[string]time.Time{}}
}

func (s *CaptchaStore) Issue() (id string, pngBytes []byte, err error) {
	answer := randomCaptchaCode()
	if pngBytes, err = renderCaptchaPNG(answer); err != nil {
		return "", nil, err
	}
	var exp [captchaExpLen]byte
	binary.BigEndian.PutUint64(exp[:], uint64(s.now().Add(captchaTTL).Unix()))
	nonce := randomBytes(captchaNonceLen)
	buf := make([]byte, 0, captchaExpLen+captchaNonceLen+captchaLength+s.aead.Overhead())
	buf = append(append(buf, exp[:]...), nonce...)
	buf = s.aead.Seal(buf, nonce, []byte(answer), exp[:])
	return base64.RawURLEncoding.EncodeToString(buf), pngBytes, nil
}

func (s *CaptchaStore) Verify(id, answer string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(id))
	if err != nil || len(raw) != captchaExpLen+captchaNonceLen+captchaLength+s.aead.Overhead() {
		return false
	}
	expires := time.Unix(int64(binary.BigEndian.Uint64(raw[:captchaExpLen])), 0)
	now := s.now()
	if !now.Before(expires) {
		return false
	}
	nonce := raw[captchaExpLen : captchaExpLen+captchaNonceLen]
	want, err := s.aead.Open(nil, nonce, raw[captchaExpLen+captchaNonceLen:], raw[:captchaExpLen])
	if err != nil || !s.spend(string(nonce), expires, now) {
		return false
	}
	got := strings.ToUpper(strings.TrimSpace(answer))
	return subtle.ConstantTimeCompare([]byte(got), want) == 1
}

func (s *CaptchaStore) spend(nonce string, expires, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.Sub(s.swept) >= captchaTTL {
		for k, e := range s.spent {
			if !now.Before(e) {
				delete(s.spent, k)
			}
		}
		s.swept = now
	}
	if _, used := s.spent[nonce]; used {
		return false
	}
	if len(s.spent) >= captchaMaxSpent {
		for k := range s.spent {
			delete(s.spent, k)
			break
		}
	}
	s.spent[nonce] = expires
	return true
}

func randomCaptchaCode() string {
	out := make([]byte, captchaLength)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(captchaAlphabet))))
		if err != nil {
			panic(err)
		}
		out[i] = captchaAlphabet[n.Int64()]
	}
	return string(out)
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}
