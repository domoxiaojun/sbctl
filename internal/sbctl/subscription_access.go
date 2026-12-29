package sbctl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func accessPruneDue(dir string, nowTime time.Time) bool {
	accessPruneMu.Lock()
	defer accessPruneMu.Unlock()
	last, ok := accessPruneAt[dir]
	return !ok || nowTime.Sub(last) >= accessPruneInterval
}

func markAccessPruned(dir string, nowTime time.Time) {
	accessPruneMu.Lock()
	if len(accessPruneAt) > 256 {
		accessPruneAt = map[string]time.Time{}
	}
	accessPruneAt[dir] = nowTime
	accessPruneMu.Unlock()
}
func formatAccessRecord(clientIP, ua, format, status string) string {
	if len(clientIP) > 64 {
		clientIP = clientIP[:64]
	}
	if len(ua) > 256 {
		ua = string([]rune(ua)[:min(len([]rune(ua)), 256)])
	}
	if len(format) > 32 {
		format = format[:32]
	}
	rec, err := json.Marshal(M{
		"at":         now(),
		"ip":         clientIP,
		"user_agent": ua,
		"format":     format,
		"status":     status,
	})
	check(err)
	return string(rec)
}
func (p PublicStore) RecordAccessAsync(t, clientIP, ua, format, status string) {
	if !match(`^[A-Za-z0-9_-]{40,100}$`, t) {
		return
	}
	key := hash([]byte(t))
	if len(mapping(p.cachedCurrent()[key])) == 0 {
		return
	}
	line := formatAccessRecord(clientIP, ua, format, status)
	publicAccessWriter.enqueue(p, key, clientIP, status, line)
}
func (p PublicStore) RecordAccess(t, clientIP, ua, format, status string) {
	if !match(`^[A-Za-z0-9_-]{40,100}$`, t) {
		return
	}
	key := hash([]byte(t))
	idx := p.Current()
	if len(mapping(idx[key])) == 0 {
		return
	}
	unlock := p.AccessLock()
	defer unlock()
	accessDir := p.accessDir()
	accessPath := filepath.Join(accessDir, key+".jsonl")
	isNewFile := !exists(accessPath)
	var lines []string
	if !isNewFile {
		for _, line := range strings.Split(strings.TrimSpace(string(read(accessPath))), "\n") {
			if strings.TrimSpace(line) != "" {
				lines = append(lines, line)
			}
		}
	}
	if len(lines) >= 50 {
		lines = lines[len(lines)-49:]
	}
	lines = append(lines, formatAccessRecord(clientIP, ua, format, status))
	atomicWrite(accessPath, []byte(strings.Join(lines, "\n")+"\n"), 0644)
	nowTime := time.Now()
	if isNewFile || accessPruneDue(accessDir, nowTime) {
		if entries, err := os.ReadDir(accessDir); err == nil {
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
					continue
				}
				staleKey := strings.TrimSuffix(entry.Name(), ".jsonl")
				if hashRE.MatchString(staleKey) && idx[staleKey] == nil {
					_ = os.Remove(filepath.Join(accessDir, entry.Name()))
				}
			}
			markAccessPruned(accessDir, nowTime)
		}
	}
}
func (p PublicStore) ReadAccess(key string) M {
	empty := M{"items": []M{}, "unique_ips_24h": 0, "blocked_count": 0, "leak_warning": false}
	if !hashRE.MatchString(key) {
		return empty
	}
	memLines := publicAccessWriter.snapshot(p.accessDir(), key)
	accessPath := filepath.Join(p.accessDir(), key+".jsonl")
	var raw []byte
	if err := Attempt(func() {
		if exists(accessPath) {
			raw = read(accessPath)
		}
	}); err != nil {
		raw = nil
	}
	var rawLines []string
	seen := map[string]bool{}
	if len(raw) > 0 {
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				rawLines = append(rawLines, line)
				seen[line] = true
			}
		}
	}
	for _, line := range memLines {
		line = strings.TrimSpace(line)
		if line != "" && !seen[line] {
			rawLines = append(rawLines, line)
			seen[line] = true
		}
	}
	if len(rawLines) == 0 {
		return empty
	}
	if len(rawLines) > 50 {
		rawLines = rawLines[len(rawLines)-50:]
	}
	items := make([]M, 0, len(rawLines))
	cutoff := time.Now().UTC().Add(-24 * time.Hour)
	ips24h := map[string]bool{}
	var blocked int64
	for i := len(rawLines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(rawLines[i])
		if line == "" {
			continue
		}
		var item M
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			continue
		}
		items = append(items, item)
		if str(item["status"]) == "blocked_bot" {
			blocked++
		}
		if ip := str(item["ip"]); ip != "" && str(item["status"]) == "delivered" {
			if ts, err := time.Parse(time.RFC3339Nano, str(item["at"])); err == nil && !ts.Before(cutoff) {
				ips24h[ip] = true
			}
		}
	}
	return M{
		"items":          items,
		"unique_ips_24h": len(ips24h),
		"blocked_count":  blocked,
		"leak_warning":   len(ips24h) >= 5,
	}
}
