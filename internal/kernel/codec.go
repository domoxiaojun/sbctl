package kernel

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/netip"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const MaxDocument = 2 * 1024 * 1024

// DecimalBytes serializes int64 byte counters as decimal JSON strings
// matching the OpenAPI contract wire representation.
type DecimalBytes int64

func (d DecimalBytes) String() string {
	return strconv.FormatInt(int64(d), 10)
}

func (d DecimalBytes) MarshalJSON() ([]byte, error) {
	var buf [24]byte
	b := strconv.AppendInt(buf[:0], int64(d), 10)
	out := make([]byte, len(b)+2)
	out[0] = '"'
	copy(out[1:], b)
	out[len(out)-1] = '"'
	return out, nil
}

func (d *DecimalBytes) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	*d = DecimalBytes(n)
	return nil
}

func Now() string        { return time.Now().UTC().Format("2006-01-02T15:04:05.000000Z") }
func Timestamp() float64 { return float64(time.Now().UnixNano()) / 1e9 }
func Random(n int) []byte {
	b := make([]byte, n)
	_, err := rand.Read(b)
	Check(err)
	return b
}
func Identifier(prefix string) string { return prefix + "_" + hex.EncodeToString(Random(16)) }
func Hash(b []byte) string            { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func Canonical(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	Check(e.Encode(v))
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

func PrettyJSON(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	Check(e.Encode(v))
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

func Digest(v any) string { return Hash(Canonical(v)) }

func Decode(data []byte, target any) {
	DecodeLimited(data, target, MaxDocument)
}

func DecodeStrict[T any](data []byte) T {
	return DecodeLimitedStrict[T](data, MaxDocument)
}

func DecodeLimitedStrict[T any](data []byte, limit int) T {
	var out T
	DecodeLimited(data, &out, limit)
	return out
}

func DecodeTrusted(data []byte, target any) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(target); err != nil {
		Fail("INVALID_JSON", "JSON 格式无效")
	}
}

func ObjectTrusted(data []byte) M {
	var m M
	DecodeTrusted(data, &m)
	if m == nil {
		Fail("INVALID_JSON", "需要 JSON 对象")
	}
	return m
}

func DecodeLimited(data []byte, target any, limit int) {
	if len(data) > limit {
		Fail("INPUT_TOO_LARGE", "输入超过大小限制", 413)
	}
	if !utf8.Valid(data) {
		Fail("INVALID_JSON", "JSON 编码无效")
	}
	var rootType reflect.Type
	if target != nil {
		rootType = reflect.TypeOf(target)
	}
	// Reject duplicate keys at every nesting level before typed decoding.
	// Struct targets reject EqualFold-equivalent duplicates because encoding/json matches tags via EqualFold.
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	checkJSON(d, 0, rootType)
	if _, err := d.Token(); err != io.EOF {
		Fail("INVALID_JSON", "JSON 包含多余内容")
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		Fail("INVALID_REQUEST", "请求参数不符合接口约定", 422)
	}
}

func unwrapJSONType(t reflect.Type) reflect.Type {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

// foldJSONKey maps every rune to the smallest rune in its Unicode SimpleFold
// equivalence class, matching Go encoding/json's strings.EqualFold semantics
// (including U+017F 'ſ' -> 's' and U+212A 'K' -> 'k').
func foldJSONKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < utf8.RuneSelf {
			if r >= 'a' && r <= 'z' {
				r -= 'a' - 'A'
			}
			b.WriteByte(byte(r))
			continue
		}
		minR := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < minR {
				minR = next
			}
		}
		b.WriteRune(minR)
	}
	return b.String()
}

func structFieldTypeForJSONKey(st reflect.Type, key string) reflect.Type {
	var foldedMatch reflect.Type
	for i := 0; i < st.NumField(); i++ {
		f := st.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name := f.Name
		if idx := strings.IndexByte(tag, ','); idx >= 0 {
			if tag[:idx] != "" {
				name = tag[:idx]
			}
		} else if tag != "" {
			name = tag
		}
		if f.Anonymous && tag == "" {
			if ft := unwrapJSONType(f.Type); ft != nil && ft.Kind() == reflect.Struct {
				if sub := structFieldTypeForJSONKey(ft, key); sub != nil {
					return sub
				}
			}
			continue
		}
		if name == key {
			return f.Type
		}
		if foldedMatch == nil && strings.EqualFold(name, key) {
			foldedMatch = f.Type
		}
	}
	return foldedMatch
}

func checkJSON(d *json.Decoder, depth int, targetType reflect.Type) {
	if depth > 100 {
		Fail("INVALID_JSON", "JSON 嵌套过深")
	}
	t, err := d.Token()
	if err != nil {
		Fail("INVALID_JSON", "JSON 格式无效")
	}
	delim, ok := t.(json.Delim)
	if !ok {
		return
	}
	tt := unwrapJSONType(targetType)
	isStruct := tt != nil && tt.Kind() == reflect.Struct
	switch delim {
	case '{':
		seen := map[string]bool{}
		for d.More() {
			k, e := d.Token()
			if e != nil {
				Fail("INVALID_JSON", "JSON 格式无效")
			}
			s, ok := k.(string)
			key := s
			if isStruct {
				key = foldJSONKey(s)
			}
			if !ok || seen[key] {
				Fail("INVALID_JSON", "JSON 包含重复字段")
			}
			seen[key] = true
			var childType reflect.Type
			if isStruct {
				childType = structFieldTypeForJSONKey(tt, s)
			} else if tt != nil && tt.Kind() == reflect.Map {
				childType = tt.Elem()
			}
			checkJSON(d, depth+1, childType)
		}
	case '[':
		var elemType reflect.Type
		if tt != nil && (tt.Kind() == reflect.Slice || tt.Kind() == reflect.Array) {
			elemType = tt.Elem()
		}
		for d.More() {
			checkJSON(d, depth+1, elemType)
		}
	default:
		Fail("INVALID_JSON", "JSON 格式无效")
	}
	_, err = d.Token()
	if err != nil {
		Fail("INVALID_JSON", "JSON 格式无效")
	}
}

func Object(data []byte) M {
	var m M
	Decode(data, &m)
	if m == nil {
		Fail("INVALID_JSON", "需要 JSON 对象")
	}
	return m
}

func Str(v any) string {
	switch s := v.(type) {
	case nil:
		return ""
	case string:
		return s
	case []byte:
		return string(s)
	case int64:
		return strconv.FormatInt(s, 10)
	case int:
		return strconv.Itoa(s)
	case float64:
		return strconv.FormatFloat(s, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(s), 'f', -1, 32)
	case json.Number:
		return s.String()
	case bool:
		return strconv.FormatBool(s)
	default:
		return fmt.Sprint(v)
	}
}

func Integer(v any) int64 {
	if v == nil {
		return 0
	}
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		r, e := n.Int64()
		Check(e)
		return r
	}
	r, e := strconv.ParseInt(Str(v), 10, 64)
	Check(e)
	return r
}

func Boolean(v any) bool { b, _ := v.(bool); return b }

func Mapping(v any) M {
	m, _ := v.(map[string]any)
	if m == nil {
		return M{}
	}
	return m
}

func Array(v any) []any {
	if v == nil {
		return []any{}
	}
	if a, ok := v.([]any); ok {
		return a
	}
	var a []any
	DecodeTrusted(Canonical(v), &a)
	return a
}

func StringsOf(v any) []string {
	r := []string{}
	for _, s := range Array(v) {
		r = append(r, Str(s))
	}
	return r
}

func Pick(m M, keys ...string) M {
	r := M{}
	for _, k := range keys {
		r[k] = m[k]
	}
	return r
}

func Merge(a M, b M) M {
	for k, v := range b {
		a[k] = v
	}
	return a
}

func Without(m M, keys ...string) M {
	r := M{}
	for k, v := range m {
		r[k] = v
	}
	for _, k := range keys {
		delete(r, k)
	}
	return r
}

func Contains(a []string, s string) bool {
	for _, v := range a {
		if v == s {
			return true
		}
	}
	return false
}

func Counter(v any) int64 {
	s := Str(v)
	if s == "" || strings.Trim(s, "0123456789") != "" {
		Fail("COUNTER_INVALID", "流量计数无效")
	}
	n, e := strconv.ParseInt(s, 10, 64)
	if e != nil || n < 0 {
		Fail("COUNTER_INVALID", "流量计数超出范围")
	}
	return n
}

func Stamp(s string) time.Time {
	t, e := time.Parse(time.RFC3339Nano, s)
	if e != nil {
		Fail("SNAPSHOT_TIME", "时间格式无效")
	}
	return t
}

var (
	TrafficZone = time.FixedZone("Asia/Singapore", 8*60*60)
	identityRE  = regexp.MustCompile(`^[a-z][a-z0-9_-]{2,79}$`)
	regexCache  sync.Map
)

func IsValidIdentity(s string) bool {
	return identityRE.MatchString(s)
}

func ValidIdentity(s string) {
	if !identityRE.MatchString(s) {
		Fail("INVALID_REQUEST", "身份标识无效", 422)
	}
}

func Match(pattern, s string) bool {
	if cached, ok := regexCache.Load(pattern); ok {
		return cached.(*regexp.Regexp).MatchString(s)
	}
	re := regexp.MustCompile(pattern)
	regexCache.Store(pattern, re)
	return re.MatchString(s)
}

func ProxyPrefix(value string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(value); err == nil {
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			return netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96).Masked(), true
		}
		return p.Masked(), true
	}
	if a, err := netip.ParseAddr(value); err == nil {
		a = a.WithZone("").Unmap()
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}

func UniqueStrings(in []string) []string {
	m := map[string]bool{}
	for _, s := range in {
		m[s] = true
	}
	out := make([]string, 0, len(m))
	for s := range m {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func BytesInt(v any) *big.Int {
	n := new(big.Int)
	if v != nil {
		if _, ok := n.SetString(Str(v), 10); !ok || n.Sign() < 0 {
			Fail("COUNTER_INVALID", "流量数据无效")
		}
	}
	return n
}

func FloatVal(v any) float64 {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0
		}
		return x
	case float32:
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0
		}
		return f
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, err := x.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0
		}
		return f
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0
		}
		return f
	default:
		return 0
	}
}
