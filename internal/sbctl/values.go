package sbctl

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

func str(v any) string {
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
	case json.Number:
		return s.String()
	case bool:
		return strconv.FormatBool(s)
	default:
		return fmt.Sprint(v)
	}
}
func integer(v any) int64 {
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
		check(e)
		return r
	}
	r, e := strconv.ParseInt(str(v), 10, 64)
	check(e)
	return r
}
func boolean(v any) bool { b, _ := v.(bool); return b }
func mapping(v any) M {
	m, _ := v.(map[string]any)
	if m == nil {
		return M{}
	}
	return m
}
func array(v any) []any {
	if v == nil {
		return []any{}
	}
	if a, ok := v.([]any); ok {
		return a
	}
	var a []any
	decodeTrusted(canonical(v), &a)
	return a
}
func stringsOf(v any) []string {
	r := []string{}
	for _, s := range array(v) {
		r = append(r, str(s))
	}
	return r
}
func pick(m M, keys ...string) M {
	r := M{}
	for _, k := range keys {
		r[k] = m[k]
	}
	return r
}
func merge(a M, b M) M {
	for k, v := range b {
		a[k] = v
	}
	return a
}
func without(m M, keys ...string) M {
	r := M{}
	for k, v := range m {
		r[k] = v
	}
	for _, k := range keys {
		delete(r, k)
	}
	return r
}
func contains(a []string, s string) bool {
	for _, v := range a {
		if v == s {
			return true
		}
	}
	return false
}
func counter(v any) int64 {
	s := str(v)
	if s == "" || strings.Trim(s, "0123456789") != "" {
		fail("COUNTER_INVALID", "流量计数无效")
	}
	n, e := strconv.ParseInt(s, 10, 64)
	if e != nil || n < 0 {
		fail("COUNTER_INVALID", "流量计数超出范围")
	}
	return n
}
func stamp(s string) time.Time {
	t, e := time.Parse(time.RFC3339Nano, s)
	if e != nil {
		fail("SNAPSHOT_TIME", "时间格式无效")
	}
	return t
}
