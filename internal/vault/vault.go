// Package vault implements AES-256-GCM master-key secret encryption, CSRF
// HMAC derivation, and Argon2id password hashing with zero database or HTTP dependencies.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"sbctl/internal/kernel"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

func Token(n int) string {
	return base64.RawURLEncoding.EncodeToString(kernel.Random(n))
}

type Vault struct {
	key  []byte
	aead cipher.AEAD
}

func CreateKey(path string) {
	kernel.Check(os.MkdirAll(filepath.Dir(path), 0700))
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(e) {
		kernel.Fail("KEY_EXISTS", "加密密钥已存在，拒绝覆盖")
	}
	kernel.Check(e)
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(path)
		}
	}()
	_, e = f.Write([]byte(base64.RawURLEncoding.EncodeToString(kernel.Random(32)) + "\n"))
	kernel.Check(e)
	kernel.Check(f.Sync())
	kernel.Check(f.Close())
	ok = true
	kernel.SyncDir(filepath.Dir(path))
}

func FromKeyBytes(raw []byte) *Vault {
	k, e := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if e != nil || len(k) != 32 {
		kernel.Fail("KEY_INVALID", "主密钥格式无效", 503)
	}
	b, e := aes.NewCipher(k)
	kernel.Check(e)
	a, e := cipher.NewGCM(b)
	kernel.Check(e)
	return &Vault{key: k, aead: a}
}

func NewVault(path string) *Vault {
	return FromKeyBytes(kernel.Read(path))
}

func (v *Vault) Fingerprint() string {
	return kernel.Hash(v.key)
}

func (v *Vault) SameKey(other *Vault) bool {
	return v != nil && other != nil && hmac.Equal(v.key, other.key)
}

func (v *Vault) Encrypt(value any) string {
	nonce := kernel.Random(v.aead.NonceSize())
	data := v.aead.Seal(nonce, nonce, kernel.Canonical(value), []byte("sbctl:v2"))
	return "v2:" + base64.RawURLEncoding.EncodeToString(data)
}

func (v *Vault) Decrypt(value string) any {
	if !strings.HasPrefix(value, "v2:") {
		kernel.Fail("KEY_MISMATCH", "加密数据版本不匹配", 503)
	}
	data, e := base64.RawURLEncoding.DecodeString(value[3:])
	n := v.aead.NonceSize()
	if e != nil || len(data) < n {
		kernel.Fail("KEY_MISMATCH", "密钥与数据不匹配", 503)
	}
	plain, e := v.aead.Open(nil, data[:n], data[n:], []byte("sbctl:v2"))
	if e != nil {
		kernel.Fail("KEY_MISMATCH", "密钥与数据不匹配", 503)
	}
	var r any
	kernel.DecodeTrusted(plain, &r)
	return r
}

func (v *Vault) CSRF(t string) string {
	h := hmac.New(sha256.New, v.key)
	_, _ = h.Write([]byte("csrf:" + t))
	return fmt.Sprintf("%x", h.Sum(nil))
}

const (
	ProductionArgon2Time    uint32 = 3
	ProductionArgon2Memory  uint32 = 64 * 1024
	ProductionArgon2Threads uint8  = 4
)

type Argon2Params struct {
	Time    uint32
	Memory  uint32
	Threads uint8
}

func DefaultArgon2Params() Argon2Params {
	return Argon2Params{
		Time:    ProductionArgon2Time,
		Memory:  ProductionArgon2Memory,
		Threads: ProductionArgon2Threads,
	}
}

func (p Argon2Params) Format() string {
	return fmt.Sprintf("m=%d,t=%d,p=%d", p.Memory, p.Time, p.Threads)
}

func PasswordHash(password string, params Argon2Params) string {
	salt := kernel.Random(16)
	key := argon2.IDKey([]byte(password), salt, params.Time, params.Memory, params.Threads, 32)
	return "$argon2id$v=19$" + params.Format() + "$" + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(key)
}

func PasswordValidWithParams(encoded, password string, params Argon2Params) bool {
	p := strings.Split(encoded, "$")
	if len(p) != 6 || p[1] != "argon2id" || p[2] != "v=19" || p[3] != params.Format() {
		return false
	}
	s, e := base64.RawStdEncoding.DecodeString(p[4])
	if e != nil || len(s) != 16 {
		return false
	}
	k, e := base64.RawStdEncoding.DecodeString(p[5])
	if e != nil || len(k) != 32 {
		return false
	}
	actual := argon2.IDKey([]byte(password), s, params.Time, params.Memory, params.Threads, 32)
	return subtle.ConstantTimeCompare(k, actual) == 1
}

func ParseArgon2Params(raw string, minMemoryFloor uint32) (Argon2Params, bool) {
	parts := strings.Split(raw, ",")
	if len(parts) != 3 {
		return Argon2Params{}, false
	}
	if !strings.HasPrefix(parts[0], "m=") || !strings.HasPrefix(parts[1], "t=") || !strings.HasPrefix(parts[2], "p=") {
		return Argon2Params{}, false
	}
	mVal, err := strconv.ParseUint(parts[0][2:], 10, 32)
	if err != nil {
		return Argon2Params{}, false
	}
	tVal, err := strconv.ParseUint(parts[1][2:], 10, 32)
	if err != nil {
		return Argon2Params{}, false
	}
	pVal, err := strconv.ParseUint(parts[2][2:], 10, 8)
	if err != nil {
		return Argon2Params{}, false
	}
	m, t, p := uint32(mVal), uint32(tVal), uint8(pVal)
	minMem := min(uint32(8192), minMemoryFloor)
	if m < minMem || m > 512*1024 || t < 1 || t > 10 || p < 1 || p > 16 {
		return Argon2Params{}, false
	}
	return Argon2Params{Time: t, Memory: m, Threads: p}, true
}

func PasswordValid(encoded, password string, fallback Argon2Params) bool {
	p := strings.Split(encoded, "$")
	if len(p) == 6 && p[1] == "argon2id" && p[2] == "v=19" {
		if parsed, ok := ParseArgon2Params(p[3], fallback.Memory); ok {
			return PasswordValidWithParams(encoded, password, parsed)
		}
	}
	return PasswordValidWithParams(encoded, password, fallback)
}
