package sbctl

import (
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

func isTrafficDayMidnight(t time.Time) bool {
	in := t.In(trafficZone)
	return in.Hour() == 0 && in.Minute() == 0 && in.Second() == 0 && in.Nanosecond() == 0
}

func startOfTrafficDay(t time.Time) time.Time {
	in := t.In(trafficZone)
	return time.Date(in.Year(), in.Month(), in.Day(), 0, 0, 0, 0, trafficZone)
}

type cachedHistoryDir struct {
	modNano int64
	present map[string]bool
}

var historyDirCache = struct {
	sync.RWMutex
	entries map[string]cachedHistoryDir
}{entries: map[string]cachedHistoryDir{}}

func readHistoryDirCached(dir string) map[string]bool {
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		check(err)
	}
	modNano := info.ModTime().UnixNano()
	historyDirCache.RLock()
	if cached, ok := historyDirCache.entries[dir]; ok && cached.modNano == modNano {
		historyDirCache.RUnlock()
		return cached.present
	}
	historyDirCache.RUnlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		check(err)
	}
	present := make(map[string]bool, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			present[e.Name()] = true
		}
	}
	historyDirCache.Lock()
	if len(historyDirCache.entries) >= 256 {
		clear(historyDirCache.entries)
	}
	historyDirCache.entries[dir] = cachedHistoryDir{modNano: modNano, present: present}
	historyDirCache.Unlock()
	return present
}

func inboundCycleUsage(s Settings, nodeID string, cycleStart, cycleEnd, nowTime time.Time) (upSum, downSum, boundaryUp, boundaryDown *big.Int, completeness string) {
	upSum, downSum = new(big.Int), new(big.Int)
	boundaryUp, boundaryDown = new(big.Int), new(big.Int)
	coverage := historyCoverage{through: cycleStart}

	localNow := nowTime.In(trafficZone)
	tomorrow := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, trafficZone).AddDate(0, 0, 1)
	dir := filepath.Dir(historyPath(s.TrafficSnapshot, nodeID, "2000-01-01"))
	present := readHistoryDirCached(dir)

	effectiveEnd := cycleEnd
	if nowTime.Before(effectiveEnd) {
		effectiveEnd = nowTime
	}
	splitWithoutHours := false
	addDoc := func(doc M, rangeStart, rangeEnd time.Time) {
		doc = historyForRange(doc, rangeStart, cycleStart, cycleEnd)
		up, down := inboundBoundaryBytes(doc, cycleStart)
		boundaryUp.Add(boundaryUp, up)
		boundaryDown.Add(boundaryDown, down)
		coverage.add(doc)
		for _, raw := range mapping(doc["inbounds"]) {
			m := mapping(raw)
			upSum.Add(upSum, bytesInt(m["upload_bytes"]))
			downSum.Add(downSum, bytesInt(m["download_bytes"]))
		}
		_ = rangeEnd
	}

	if present != nil {
		if isTrafficDayMidnight(cycleStart) && isTrafficDayMidnight(cycleEnd) {
			scanEnd := cycleEnd.In(trafficZone)
			if scanEnd.After(tomorrow) {
				scanEnd = tomorrow
			}
			for day := cycleStart.In(trafficZone); day.Before(scanEnd); day = day.AddDate(0, 0, 1) {
				dayKey := day.Format(time.DateOnly)
				if !present[dayKey+".json"] {
					continue
				}
				doc := readHistoryDay(s.TrafficSnapshot, nodeID, day)
				if doc == nil {
					continue
				}
				addDoc(doc, day, day.AddDate(0, 0, 1))
			}
		} else {
			scanEnd := startOfTrafficDay(cycleEnd.Add(-time.Nanosecond)).AddDate(0, 0, 1)
			if scanEnd.After(tomorrow) {
				scanEnd = tomorrow
			}
			firstDay := startOfTrafficDay(cycleStart)
			for day := firstDay; day.Before(scanEnd); day = day.AddDate(0, 0, 1) {
				dayEnd := day.AddDate(0, 0, 1)
				dayKey := day.Format(time.DateOnly)
				if !day.Before(cycleStart) && !dayEnd.After(cycleEnd) {
					if present[dayKey+".json"] {
						if doc := readHistoryDay(s.TrafficSnapshot, nodeID, day); doc != nil {
							addDoc(doc, day, dayEnd)
						}
					}
					continue
				}
				if present[dayKey+".hours.json"] {
					hoursDoc := mapping(historyDocument(hoursPath(s.TrafficSnapshot, nodeID, dayKey))["hours"])
					for hr := day; hr.Before(dayEnd); hr = hr.Add(time.Hour) {
						hrEnd := hr.Add(time.Hour)
						if !hrEnd.After(cycleStart) || !hr.Before(cycleEnd) {
							continue
						}
						if hr.Before(cycleStart) || hrEnd.After(cycleEnd) {
							// A fractional-hour reset (e.g. Asia/Kolkata) cannot
							// apportion a whole hourly bucket between two cycles.
							splitWithoutHours = true
							continue
						}
						if hDoc := mapping(hoursDoc[hr.Format("15")]); len(hDoc) > 0 {
							addDoc(hDoc, hr, hrEnd)
						}
					}
				} else if present[dayKey+".json"] {
					splitWithoutHours = true
				}
			}
		}
	}

	completeness = coverage.status(effectiveEnd)
	if splitWithoutHours && completeness == "complete" {
		completeness = "partial"
	}
	return upSum, downSum, boundaryUp, boundaryDown, completeness
}
