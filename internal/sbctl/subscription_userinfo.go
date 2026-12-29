package sbctl

import (
	"fmt"
	"math/big"
	"strings"
	"time"
)

func parseSubscriptionUserinfo(raw string) (up, down, total, expire string) {
	for _, part := range strings.Split(raw, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "upload":
			up = strings.TrimSpace(v)
		case "download":
			down = strings.TrimSpace(v)
		case "total":
			total = strings.TrimSpace(v)
		case "expire":
			expire = strings.TrimSpace(v)
		}
	}
	return up, down, total, expire
}

func buildSubscriptionUserinfo(q UserQuotaView, mgmt M) string {
	up := "0"
	down := "0"
	if q.Upload != nil {
		up = q.Upload.String()
	}
	if q.Download != nil {
		down = q.Download.String()
	}
	infoParts := []string{"upload=" + up, "download=" + down}
	if quota := str(mgmt["quota_limit_bytes"]); quota != "" && quota != "0" {
		infoParts = append(infoParts, "total="+quota)
	}
	if expRaw := str(mgmt["expires_at"]); expRaw != "" {
		if exp, err := time.Parse(time.RFC3339Nano, expRaw); err == nil {
			infoParts = append(infoParts, fmt.Sprintf("expire=%d", exp.Unix()))
		}
	}
	return strings.Join(infoParts, "; ")
}

const userinfoSyncThresholdBytes = 10 * 1024 * 1024
const userinfoSyncInterval = 5 * time.Minute

func shouldSyncUserinfoWithLast(lastSync, liveUserinfo, nextUserinfo string) bool {
	if liveUserinfo == nextUserinfo {
		return false
	}
	if liveUserinfo == "" {
		return true
	}
	liveUp, liveDown, liveTotal, liveExpire := parseSubscriptionUserinfo(liveUserinfo)
	nextUp, nextDown, nextTotal, nextExpire := parseSubscriptionUserinfo(nextUserinfo)
	if liveTotal != nextTotal || liveExpire != nextExpire {
		return true
	}
	liveUsed := new(big.Int).Add(bytesInt(liveUp), bytesInt(liveDown))
	nextUsed := new(big.Int).Add(bytesInt(nextUp), bytesInt(nextDown))
	if liveUsed.Sign() == 0 && nextUsed.Sign() > 0 {
		return true
	}
	if nextUsed.Cmp(liveUsed) < 0 {
		return true
	}
	diff := new(big.Int).Sub(nextUsed, liveUsed)
	diff.Abs(diff)
	if diff.Cmp(big.NewInt(userinfoSyncThresholdBytes)) >= 0 {
		return true
	}
	if lastSync == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, lastSync)
	return err != nil || time.Since(t) >= userinfoSyncInterval
}

func shouldSyncUserinfo(d *DB, userID, liveUserinfo, nextUserinfo string) bool {
	if liveUserinfo == nextUserinfo {
		return false
	}
	if liveUserinfo == "" {
		return true
	}
	return shouldSyncUserinfoWithLast(str(d.Value("SELECT value FROM meta WHERE key=?", "userinfo_sync:"+userID)), liveUserinfo, nextUserinfo)
}
