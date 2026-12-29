package sbctl

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"golang.org/x/crypto/argon2"
	"os"
	"path/filepath"
	"strings"
)

func token(n int) string { return base64.RawURLEncoding.EncodeToString(random(n)) }

type Vault struct {
	key  []byte
	aead cipher.AEAD
}

func CreateKey(path string) {
	check(os.MkdirAll(filepath.Dir(path), 0700))
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(e) {
		fail("KEY_EXISTS", "加密密钥已存在，拒绝覆盖")
	}
	check(e)
	defer f.Close()
	_, e = f.Write([]byte(base64.RawURLEncoding.EncodeToString(random(32)) + "\n"))
	check(e)
	check(f.Sync())
}
func NewVault(path string) *Vault {
	k, e := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(read(path))))
	if e != nil || len(k) != 32 {
		fail("KEY_INVALID", "主密钥格式无效", 503)
	}
	b, e := aes.NewCipher(k)
	check(e)
	a, e := cipher.NewGCM(b)
	check(e)
	return &Vault{k, a}
}
func (v *Vault) Encrypt(value any) string {
	nonce := random(v.aead.NonceSize())
	data := v.aead.Seal(nonce, nonce, canonical(value), []byte("sbctl:v2"))
	return "v2:" + base64.RawURLEncoding.EncodeToString(data)
}
func (v *Vault) Decrypt(value string) any {
	if !strings.HasPrefix(value, "v2:") {
		fail("KEY_MISMATCH", "加密数据版本不匹配", 503)
	}
	data, e := base64.RawURLEncoding.DecodeString(value[3:])
	n := v.aead.NonceSize()
	if e != nil || len(data) < n {
		fail("KEY_MISMATCH", "密钥与数据不匹配", 503)
	}
	plain, e := v.aead.Open(nil, data[:n], data[n:], []byte("sbctl:v2"))
	if e != nil {
		fail("KEY_MISMATCH", "密钥与数据不匹配", 503)
	}
	var r any
	decodeTrusted(plain, &r)
	return r
}
func (v *Vault) CSRF(t string) string {
	h := hmac.New(sha256.New, v.key)
	_, _ = h.Write([]byte("csrf:" + t))
	return fmt.Sprintf("%x", h.Sum(nil))
}

const (
	productionArgon2Time    uint32 = 3
	productionArgon2Memory  uint32 = 64 * 1024
	productionArgon2Threads uint8  = 4
)

type argon2Params struct {
	time    uint32
	memory  uint32
	threads uint8
}

func (p argon2Params) format() string {
	return fmt.Sprintf("m=%d,t=%d,p=%d", p.memory, p.time, p.threads)
}

var activeArgon2Params = argon2Params{
	time:    productionArgon2Time,
	memory:  productionArgon2Memory,
	threads: productionArgon2Threads,
}

func passwordHashWithParams(password string, params argon2Params) string {
	salt := random(16)
	key := argon2.IDKey([]byte(password), salt, params.time, params.memory, params.threads, 32)
	return "$argon2id$v=19$" + params.format() + "$" + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(key)
}
func passwordValidWithParams(encoded, password string, params argon2Params) bool {
	p := strings.Split(encoded, "$")
	if len(p) != 6 || p[1] != "argon2id" || p[2] != "v=19" || p[3] != params.format() {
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
	actual := argon2.IDKey([]byte(password), s, params.time, params.memory, params.threads, 32)
	return subtle.ConstantTimeCompare(k, actual) == 1
}
func passwordHash(password string) string {
	return passwordHashWithParams(password, activeArgon2Params)
}
func passwordValid(encoded, password string) bool {
	return passwordValidWithParams(encoded, password, activeArgon2Params)
}
