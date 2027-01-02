package sbctl

import (
	"net/url"
	"sbctl/internal/traffic"
	"strconv"
	"time"
)

const liveMinuteRetention = traffic.LiveMinuteRetention

var liveMinuteBuffer = traffic.NewLiveMinuteBuffer()

func toLiveSampleInput(s *liveSample) traffic.LiveSampleInput {
	if s == nil {
		return traffic.LiveSampleInput{}
	}
	return traffic.LiveSampleInput{
		RateValid:         s.RateValid,
		SampledAt:         s.SampledAt,
		UploadBps:         s.UploadBps,
		DownloadBps:       s.DownloadBps,
		ActiveConnections: s.ActiveConnections,
	}
}

func bufferLiveMinute(dbPath, node string, s *liveSample, received time.Time) {
	if s == nil {
		return
	}
	liveMinuteBuffer.Buffer(dbPath, node, toLiveSampleInput(s), received)
}

func dropBufferedLiveMinutes(dbPath, node string) {
	liveMinuteBuffer.Drop(dbPath, node)
}

func flushPendingLiveMinutes(dbPath string) {
	liveMinuteBuffer.Flush(dbPath, func(path string, fn func(*DB)) {
		transaction(path, true, fn)
	}, func(err error) {
		logInternalError("flush_live_minutes", err)
	})
}

func flushNodePendingLiveMinutesTx(d *DB, dbPath, node string) {
	liveMinuteBuffer.FlushNodeTx(d, dbPath, node)
}

func recordLiveMinute(d *DB, node string, s *liveSample, received time.Time) {
	if s == nil {
		return
	}
	liveMinuteBuffer.RecordTx(d, node, toLiveSampleInput(s), received)
}

func (v Views) liveMinutes(q url.Values, nowTime time.Time) M {
	filterNodes := parseNodeFilter(q)
	minutes := 60
	if raw := q.Get("minutes"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 1440 {
			fail("DATE_RANGE_INVALID", "分钟窗口须为 1 至 1440", 422)
		}
		minutes = n
	}
	nowTime = nowTime.UTC()
	limit := nowTime.Truncate(time.Minute).Add(time.Minute)
	end := limit
	if raw := q.Get("to"); raw != "" {
		value, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			fail("DATE_RANGE_INVALID", "分钟回看的结束时间无效", 422)
		}
		end = value.UTC().Truncate(time.Minute)
	}
	start := end.Add(-time.Duration(minutes) * time.Minute)
	oldest := limit.Add(-liveMinuteRetention)
	if end.After(limit) || !end.After(oldest) {
		fail("DATE_RANGE_INVALID", "分钟历史最多保留 7 天", 422)
	}
	if start.Before(oldest) {
		start = oldest
	}
	nodes := v.liveNodeIDsFor(filterNodes)
	points := make([]M, 0, minutes)
	for tm := start; tm.Before(end); tm = tm.Add(time.Minute) {
		points = append(points, M{"timestamp": tm.Format(time.RFC3339), "sampled_nodes": 0, "rate_nodes": 0, "sample_count": 0, "rate_sample_count": 0, "avg_upload_bps": nil, "avg_download_bps": nil, "avg_active_connections": nil, "peak_node_upload_bps": nil, "peak_node_download_bps": nil})
	}
	if len(nodes) > 0 && exists(v.Settings.TrafficDB) {
		flushPendingLiveMinutes(v.Settings.TrafficDB)
		readTrafficDB(v.Settings.TrafficDB, func(d *DB) {
			args := []any{start.Unix(), end.Unix()}
			filter := ""
			if clause, nodeArgs := nodeSQLIn("node_id", filterNodes); clause != "" {
				filter = " AND " + clause
				args = append(args, nodeArgs...)
			}
			rows := d.Rows(`SELECT minute,count(*) AS sampled_nodes,sum(samples>baseline_samples) AS rate_nodes,sum(samples) AS sample_count,sum(samples-baseline_samples) AS rate_sample_count,
   sum(upload_sum/nullif(samples-baseline_samples,0)) AS avg_upload_bps,sum(download_sum/nullif(samples-baseline_samples,0)) AS avg_download_bps,sum(active_sum/samples) AS avg_active_connections,
   max(upload_peak) FILTER (WHERE samples>baseline_samples) AS peak_node_upload_bps,max(download_peak) FILTER (WHERE samples>baseline_samples) AS peak_node_download_bps
   FROM live_minutes WHERE minute>=? AND minute<?`+filter+` GROUP BY minute ORDER BY minute`, args...)
			for _, row := range rows {
				n := integer(row["minute"])
				delete(row, "minute")
				merge(points[(n-start.Unix())/60], row)
			}
		})
	}
	return M{"as_of": nowTime.Format(time.RFC3339Nano), "from": start.Format(time.RFC3339), "to": end.Format(time.RFC3339), "retention_days": 7, "expected_node_count": len(nodes), "points": points}
}

type finishedLiveMinute = traffic.FinishedLiveMinute

func finishedMinutes(raw any, received time.Time) []finishedLiveMinute {
	return traffic.ParseFinishedMinutes(raw, received)
}

func receiveFinishedMinutesTx(d *DB, node, ledger string, rows []finishedLiveMinute, received time.Time) string {
	return traffic.ReceiveFinishedMinutesTx(d, node, ledger, rows, received)
}

func (t Traffic) receiveFinishedMinutes(node, ledger string, rows []finishedLiveMinute, received time.Time) string {
	if len(rows) == 0 {
		return ""
	}
	var ack string
	transaction(t.Path, true, func(d *DB) {
		ack = traffic.ReceiveFinishedMinutesTx(d, node, ledger, rows, received)
	})
	return ack
}
