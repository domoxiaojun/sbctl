package sbctl

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"time"
	_ "time/tzdata"
	"unicode/utf8"
)

type M = map[string]any

const MaxDocument = 2 * 1024 * 1024
const Version = "0.19.2"

type Fault struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"-"`
}

func (f *Fault) Error() string { return f.Code + ": " + f.Message }
func fail(code, message string, status ...int) {
	s := 400
	if len(status) > 0 {
		s = status[0]
	}
	panic(&Fault{code, message, s})
}
func check(err error) {
	if err != nil {
		panic(err)
	}
}

// Attempt is the boundary for a complete operation. Database/file helpers abort
// by raising an error; deferred transaction cleanup always runs before recovery.
// Runtime panics are never disguised as a domain error.
func Attempt(fn func()) (err error) {
	defer func() {
		if p := recover(); p != nil {
			if _, ok := p.(runtime.Error); ok {
				panic(p)
			}
			if e, ok := p.(error); ok {
				err = e
			} else {
				panic(p)
			}
		}
	}()
	fn()
	return
}
func PublicFault(err error) *Fault {
	var f *Fault
	if errors.As(err, &f) {
		return f
	}
	return &Fault{"SERVICE_ERROR", "服务暂不可用，请查看运维状态", 503}
}
func now() string                     { return time.Now().UTC().Format("2006-01-02T15:04:05.000000Z") }
func timestamp() float64              { return float64(time.Now().UnixNano()) / 1e9 }
func random(n int) []byte             { b := make([]byte, n); _, err := rand.Read(b); check(err); return b }
func identifier(prefix string) string { return prefix + "_" + hex.EncodeToString(random(16)) }
func hash(b []byte) string            { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func canonical(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	check(e.Encode(v))
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}
func digest(v any) string { return hash(canonical(v)) }
func decode(data []byte, target any) {
	decodeLimited(data, target, MaxDocument)
}

func decodeTrusted(data []byte, target any) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(target); err != nil {
		fail("INVALID_JSON", "JSON 格式无效")
	}
}

func objectTrusted(data []byte) M {
	var m M
	decodeTrusted(data, &m)
	if m == nil {
		fail("INVALID_JSON", "需要 JSON 对象")
	}
	return m
}

func decodeLimited(data []byte, target any, limit int) {
	if len(data) > limit {
		fail("INPUT_TOO_LARGE", "输入超过大小限制", 413)
	}
	if !utf8.Valid(data) {
		fail("INVALID_JSON", "JSON 编码无效")
	}
	// Reject duplicate keys at every nesting level before typed decoding.
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	checkJSON(d, 0)
	if _, err := d.Token(); err != io.EOF {
		fail("INVALID_JSON", "JSON 包含多余内容")
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		fail("INVALID_REQUEST", "请求参数不符合接口约定", 422)
	}
}
func checkJSON(d *json.Decoder, depth int) {
	if depth > 100 {
		fail("INVALID_JSON", "JSON 嵌套过深")
	}
	t, err := d.Token()
	if err != nil {
		fail("INVALID_JSON", "JSON 格式无效")
	}
	delim, ok := t.(json.Delim)
	if !ok {
		return
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for d.More() {
			k, e := d.Token()
			if e != nil {
				fail("INVALID_JSON", "JSON 格式无效")
			}
			s, ok := k.(string)
			if !ok || seen[s] {
				fail("INVALID_JSON", "JSON 包含重复字段")
			}
			seen[s] = true
			checkJSON(d, depth+1)
		}
	case '[':
		for d.More() {
			checkJSON(d, depth+1)
		}
	default:
		fail("INVALID_JSON", "JSON 格式无效")
	}
	_, err = d.Token()
	if err != nil {
		fail("INVALID_JSON", "JSON 格式无效")
	}
}
func object(data []byte) M {
	var m M
	decode(data, &m)
	if m == nil {
		fail("INVALID_JSON", "需要 JSON 对象")
	}
	return m
}
