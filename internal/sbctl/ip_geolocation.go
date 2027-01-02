package sbctl

import (
	"net/netip"
	"path/filepath"
	"sbctl/internal/geoip"
	"strings"
	"sync"

	geoip2 "github.com/oschwald/geoip2-golang/v2"
)

const (
	maxGeoDBBytes  = geoip.MaxGeoDBBytes
	xdbHeaderLen   = geoip.XDBHeaderLen
	xdbVectorCols  = geoip.XDBVectorCols
	xdbVectorBytes = geoip.XDBVectorBytes
	xdbVectorSize  = geoip.XDBVectorSize
)

type connectionGeo = geoip.Engine
type ipLocation = geoip.Location
type geoLookupCache = geoip.LookupCache
type ipinfoRecord = geoip.IPInfoRecord
type geoChinaReader = geoip.GeoChinaReader

func newGeoLookupCache(g *connectionGeo) *geoLookupCache { return geoip.NewLookupCache(g) }
func classifyIPAddress(a netip.Addr) string              { return geoip.ClassifyIPAddress(a) }
func connectionIP(raw string) netip.Addr                 { return geoip.ConnectionIP(raw) }
func publicGeoIP(a netip.Addr) bool                      { return geoip.PublicGeoIP(a) }
func sameAdminDivision(a, b string) bool                 { return geoip.SameAdminDivision(a, b) }
func adminDivisionType(s string) (string, int)           { return geoip.AdminDivisionType(s) }
func resolveCNDivision(c uint32) (string, string, string) { return geoip.ResolveCNDivision(c) }
func parseXDBChinaRegion(r, d string, isV3 bool) ipLocation { return geoip.ParseXDBChinaRegion(r, d, isV3) }
func readChinaLocation(r *geoChinaReader, a netip.Addr) ipLocation { return geoip.ReadChinaLocation(r, a) }
func openGeoChina(path string, budget int64) (*geoChinaReader, error) { return geoip.OpenGeoChina(path, budget) }
func openGeoWorld(path string) (any, string)             { return geoip.OpenGeoWorld(path) }
func openGeoASN(path string) (any, string)               { return geoip.OpenGeoASN(path) }
func supportedWorldMMDBType(t string) bool               { return geoip.SupportedWorldMMDBType(t) }
func mmdbCityToLocation(r *geoip2.City, d string) ipLocation { return geoip.MMDBCityToLocation(r, d) }
func mmdbCityToLocationWithOptions(r *geoip2.City, provider string, isDBIP bool, dbDate string) ipLocation {
	return geoip.MMDBCityToLocationWithOptions(r, provider, isDBIP, dbDate)
}
func mmdbEnterpriseToLocation(r *geoip2.Enterprise, provider string, isDBIP bool, dbDate string) ipLocation {
	return geoip.MMDBEnterpriseToLocation(r, provider, isDBIP, dbDate)
}
func ipinfoToLocation(r ipinfoRecord, d string) ipLocation { return geoip.IPInfoToLocation(r, d) }
func chooseIPLocation(a netip.Addr, w, cn func(netip.Addr) ipLocation) ipLocation {
	return geoip.ChooseIPLocation(a, w, cn)
}
func chooseIPLocationWithASN(a netip.Addr, w, cn func(netip.Addr) ipLocation, asnFn func(netip.Addr) (uint, string, string)) ipLocation {
	return geoip.ChooseIPLocationWithASN(a, w, cn, asnFn)
}
func mergeChinaLocations(p, s ipLocation) ipLocation { return geoip.MergeChinaLocations(p, s) }

func managedIPGeoDir(s Settings) string {
	if strings.TrimSpace(s.ControlDB) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.ControlDB), "ip-geo")
}

func resolveGeoPaths(s Settings) geoip.Paths {
	return resolveGeoPathsWithOverride(s, managedIPGeoOverrideEnabled(s))
}

func resolveGeoPathsWithOverride(s Settings, managedOverride bool) geoip.Paths {
	res := geoip.Paths{
		World:  strings.TrimSpace(s.IPGeoWorldMMDB),
		ASN:    strings.TrimSpace(s.IPGeoASNMMDB),
		China4: strings.TrimSpace(s.IPGeoChinaIPv4),
		China6: strings.TrimSpace(s.IPGeoChinaIPv6),
	}
	dir := managedIPGeoDir(s)
	if dir == "" {
		return res
	}
	pickManagedFirst := func(explicit string, candidates ...string) (string, bool) {
		for _, candidate := range candidates {
			if exists(candidate) {
				if explicit == "" || managedOverride {
					return candidate, true
				}
			}
		}
		return explicit, false
	}
	res.World, res.WorldManaged = pickManagedFirst(res.World, filepath.Join(dir, "world.mmdb"))
	res.ASN, res.ASNManaged = pickManagedFirst(res.ASN, filepath.Join(dir, "asn.mmdb"))
	cn4Candidates := []string{
		filepath.Join(dir, "china_ipv4.db"),
		filepath.Join(dir, "china_ipv4.mmdb"),
		filepath.Join(dir, "china_ipv4.xdb"),
		filepath.Join(dir, "china_ipv4.ipdb"),
	}
	cn6Candidates := []string{
		filepath.Join(dir, "china_ipv6.db"),
		filepath.Join(dir, "china_ipv6.mmdb"),
		filepath.Join(dir, "china_ipv6.xdb"),
		filepath.Join(dir, "china_ipv6.ipdb"),
	}
	res.China4, res.China4Managed = pickManagedFirst(res.China4, cn4Candidates...)
	if p, ok := pickManagedFirst(res.China6, cn6Candidates...); ok {
		res.China6, res.China6Managed = p, true
	} else if res.China4Managed && res.China4 != "" {
		res.China6, res.China6Managed = pickManagedFirst(res.China6, res.China4)
	} else {
		res.China6, res.China6Managed = pickManagedFirst(res.China6, cn4Candidates...)
	}
	return res
}

func loadConnectionGeo(s Settings) *connectionGeo {
	return geoip.Open(resolveGeoPaths(s))
}

func annotateLiveGeo(g *connectionGeo, snapshot M) {
	if g == nil || snapshot == nil {
		return
	}
	snapshot["ip_geolocation"] = g.StatusMap()
	cache := geoip.NewLookupCache(g)
	if items, ok := snapshot["active_items"].([]M); ok {
		for _, item := range items {
			if src := connectionIP(str(item["source_ip"])); publicGeoIP(src) {
				if resp := cache.LookupAddr(src).Response(); resp != nil {
					item["source_geo"] = resp
				}
			}
			dst := connectionIP(str(item["destination_ip"]))
			if !dst.IsValid() {
				dst = connectionIP(str(item["destination"]))
			}
			if publicGeoIP(dst) {
				if resp := cache.LookupAddr(dst).Response(); resp != nil {
					item["destination_geo"] = resp
				}
			}
		}
	}
	rankings, ok := snapshot["rankings"].(M)
	if !ok || rankings == nil {
		return
	}
	for _, key := range []string{"source_ips", "destination_ips"} {
		if list, ok := rankings[key].([]liveTarget); ok {
			for i := range list {
				if addr := connectionIP(list[i].Name); publicGeoIP(addr) {
					if resp := cache.LookupAddr(addr).Response(); resp != nil {
						list[i].Geo = resp
					}
				}
			}
		}
	}
}

var (
	connectionGeoSwapMu sync.RWMutex
	reloadIPGeoMu       sync.Mutex
	connectionGeoRefs   = map[*connectionGeo]*geoRef{}
)

type geoRef struct {
	engine *connectionGeo
	count  int64
	closed bool
}

func releaseGeoRef(ref *geoRef) {
	if ref == nil {
		return
	}
	var toClose *connectionGeo
	connectionGeoSwapMu.Lock()
	ref.count--
	if ref.count <= 0 && !ref.closed {
		ref.closed = true
		delete(connectionGeoRefs, ref.engine)
		toClose = ref.engine
	}
	connectionGeoSwapMu.Unlock()
	if toClose != nil {
		toClose.Close()
	}
}

func (c *Control) geo() *connectionGeo {
	connectionGeoSwapMu.RLock()
	g := c.connectionGeo
	connectionGeoSwapMu.RUnlock()
	return g
}

func (c *Control) acquireGeo() (*connectionGeo, func()) {
	connectionGeoSwapMu.Lock()
	g := c.connectionGeo
	if g == nil {
		connectionGeoSwapMu.Unlock()
		return nil, func() {}
	}
	ref := connectionGeoRefs[g]
	if ref == nil {
		ref = &geoRef{engine: g, count: 1}
		connectionGeoRefs[g] = ref
	}
	ref.count++
	connectionGeoSwapMu.Unlock()
	var once sync.Once
	return g, func() { once.Do(func() { releaseGeoRef(ref) }) }
}

func (c *Control) swapGeo(fresh *connectionGeo) {
	var toClose *connectionGeo
	connectionGeoSwapMu.Lock()
	old := c.connectionGeo
	c.connectionGeo = fresh
	if fresh != nil && connectionGeoRefs[fresh] == nil {
		connectionGeoRefs[fresh] = &geoRef{engine: fresh, count: 1}
	}
	if old != nil && old != fresh {
		if ref := connectionGeoRefs[old]; ref != nil {
			ref.count--
			if ref.count <= 0 && !ref.closed {
				ref.closed = true
				delete(connectionGeoRefs, old)
				toClose = old
			}
		} else {
			toClose = old
		}
	}
	connectionGeoSwapMu.Unlock()
	if toClose != nil {
		toClose.Close()
	}
}

func (c *Control) closeGeo() {
	c.swapGeo(nil)
}

func (c *Control) IPGeoSettings() M {
	return c.ipGeoSettingsWithUpdater(c.loadIPGeoUpdaterConfig())
}

func (c *Control) ipGeoSettingsWithUpdater(cfg storedIPGeoUpdaterConfig) M {
	g, release := c.acquireGeo()
	defer release()
	paths := resolveGeoPathsWithOverride(c.Settings, cfg.ManagedOverride)
	worldCfg := paths.World != ""
	asnCfg := paths.ASN != ""
	cn4Cfg := paths.China4 != ""
	cn6Cfg := paths.China6 != ""
	updater := formatIPGeoUpdaterView(cfg)
	dbInfo := func(status string, configured bool, date, dbType, prec string, managed bool, size int64) M {
		if prec == "" {
			prec = "none"
		}
		return M{
			"status":          status,
			"configured":      configured,
			"database_date":   date,
			"database_type":   dbType,
			"precision":       prec,
			"managed":         managed,
			"file_size_bytes": size,
		}
	}
	if g == nil {
		return M{
			"enabled":     false,
			"world":       dbInfo("not_configured", worldCfg, "", "", "none", paths.WorldManaged, 0),
			"asn":         dbInfo("not_configured", asnCfg, "", "", "none", paths.ASNManaged, 0),
			"china_ipv4":  dbInfo("not_configured", cn4Cfg, "", "", "none", paths.China4Managed, 0),
			"china_ipv6":  dbInfo("not_configured", cn6Cfg, "", "", "none", paths.China6Managed, 0),
			"reloaded_at": nil,
			"updater":     updater,
		}
	}
	g.RLock()
	defer g.RUnlock()
	enabled := g.WorldStatus == "ready" || g.ASNStatus == "ready" || g.China4Status == "ready" || g.China6Status == "ready"
	var reloaded any
	if g.ReloadedAt != "" {
		reloaded = g.ReloadedAt
	}
	return M{
		"enabled":     enabled,
		"world":       dbInfo(g.WorldStatus, worldCfg, g.WorldDate, g.WorldType, g.WorldPrec, g.WorldManaged, g.WorldSize),
		"asn":         dbInfo(g.ASNStatus, asnCfg, g.ASNDate, g.ASNType, g.ASNPrec, g.ASNManaged, g.ASNSize),
		"china_ipv4":  dbInfo(g.China4Status, cn4Cfg, g.China4Date, g.China4Type, g.China4Prec, g.China4Managed, g.China4Size),
		"china_ipv6":  dbInfo(g.China6Status, cn6Cfg, g.China6Date, g.China6Type, g.China6Prec, g.China6Managed, g.China6Size),
		"reloaded_at": reloaded,
		"updater":     updater,
	}
}

func (c *Control) ReloadIPGeo(actor, key string) M {
	reloadIPGeoMu.Lock()
	defer reloadIPGeoMu.Unlock()
	fresh := loadConnectionGeo(c.Settings)
	c.swapGeo(fresh)
	c.hub().ClearLiveFrames()
	if exists(c.Settings.ControlDB) {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			audit(d, actor, "reload_ip_geo", "controller", "热重载本地离线 IP 归属地数据库")
		})
		_, _, _ = c.autoFillUnknownNodeRegions(actor)
	}
	return c.IPGeoSettings()
}

func (c *Control) LookupIPGeo(raw string) M {
	raw = strings.TrimSpace(raw)
	addr := connectionIP(raw)
	if !addr.IsValid() {
		fail("INVALID_REQUEST", "请输入有效的 IPv4 或 IPv6 地址", 422)
	}
	family := "ipv4"
	if addr.Is6() {
		family = "ipv6"
	}
	cls := classifyIPAddress(addr)
	var geoResp any
	label := ""
	switch cls {
	case "loopback":
		label = "本机回环"
	case "cgnat":
		label = "CGNAT / 虚拟内网"
	case "private":
		label = "私有内网"
	case "reserved":
		label = "保留 / 文档测试网段"
	case "public":
		if g, release := c.acquireGeo(); g != nil {
			defer release()
			loc := g.LookupLocation(addr.String())
			if resp := loc.Response(); resp != nil {
				geoResp = resp
				label = loc.Label()
				if netLbl := loc.NetworkLabel(); netLbl != "" {
					if label != "" {
						label += " · " + netLbl
					} else {
						label = netLbl
					}
				}
			}
		}
	}
	return M{
		"ip":             raw,
		"normalized_ip":  addr.String(),
		"family":         family,
		"classification": cls,
		"geo":            geoResp,
		"label":          label,
	}
}
