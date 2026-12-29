package sbctl

import (
	"fmt"
	"path/filepath"
	"strings"
)

func matchesIfNoneMatch(header, etag string) bool {
	if header == "" || etag == "" {
		return false
	}
	cleanTarget := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, part := range strings.Split(header, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" || strings.TrimPrefix(cand, "W/") == cleanTarget {
			return true
		}
	}
	return false
}

func (p PublicStore) ReadConditional(t, name, ifNoneMatch, filterSuffix string) ([]byte, M, bool) {
	if !match(`^[A-Za-z0-9_-]{40,100}$`, t) || !contains(subscriptionFiles, name) {
		fail("NOT_FOUND", "订阅不存在或已撤销", 404)
	}
	key := hash([]byte(t))
	entry := mapping(p.cachedCurrent()[key])
	if len(entry) == 0 {
		fail("NOT_FOUND", "订阅不存在或已撤销", 404)
	}
	expectedHash := str(mapping(entry["files"])[name])
	if expectedHash == "" {
		fail("NOT_FOUND", "订阅格式未生成或不存在", 404)
	}
	rev := integer(entry["revision"])
	if rev < 1 {
		fail("PUBLICATION_INVALID", "订阅暂不可用", 503)
	}
	etagVal := `"` + expectedHash
	if filterSuffix != "" {
		etagVal += "-" + filterSuffix
	}
	etagVal += `"`
	meta := M{"userinfo": str(entry["userinfo"]), "etag": etagVal}
	if matchesIfNoneMatch(ifNoneMatch, etagVal) {
		return nil, meta, true
	}
	b := read(filepath.Join(p.Root, "data", key, fmt.Sprint(rev), name))
	if len(b) > 1024*1024 || hash(b) != expectedHash {
		fail("PUBLICATION_INVALID", "订阅暂不可用", 503)
	}
	return b, meta, false
}

func (p PublicStore) ReadWithMeta(t, name string) ([]byte, M) {
	b, meta, _ := p.ReadConditional(t, name, "", "")
	return b, M{"userinfo": str(meta["userinfo"])}
}
func (p PublicStore) Read(t, name string) []byte {
	b, _ := p.ReadWithMeta(t, name)
	return b
}
