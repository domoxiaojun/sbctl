package sbctl

import (
	"encoding/base64"
	"fmt"
	"net/url"
)

func renderSubscriptionEndpoint(e M, protocol, name string) (M, M, string, []string, string) {
	var surge string
	server := str(e["server"])
	port := integer(e["port"])
	sni := str(e["sni"])
	password := str(e["password"])
	uuidStr := str(e["uuid"])
	alpn := stringsOf(e["alpn"])
	tlsEnabled := e["tls"] == nil || boolean(e["tls"])
	flow := str(e["flow"])
	method := str(e["method"])
	serverPassword := str(e["server_password"])
	realityPub := str(e["reality_public_key"])
	realitySID := str(e["reality_short_id"])
	obfsType := str(e["obfs_type"])
	obfsPassword := str(e["obfs_password"])
	upMbps := integer(e["up_mbps"])
	downMbps := integer(e["down_mbps"])
	trType := str(e["transport_type"])
	trPath := str(e["transport_path"])
	trHost := str(e["transport_host"])
	trSvc := str(e["transport_service_name"])

	var p M
	var sbOutbound M
	var uri string
	switch protocol {
	case "tuic":
		if len(alpn) == 0 {
			alpn = []string{"h3"}
		}
		if !match(`^[A-Za-z0-9./_-]{1,32}$`, alpn[0]) {
			fail("SUBSCRIPTION_INVALID", "ALPN 字段无效")
		}
		p = M{"name": name, "type": "tuic", "server": server, "port": port, "uuid": uuidStr, "password": password, "sni": sni, "alpn": alpn, "congestion-controller": "cubic", "udp-relay-mode": "native", "skip-cert-verify": false, "udp": true}
		surge = fmt.Sprintf("%s = tuic-v5, %s, %d, uuid=%s, password=%s, sni=%s, alpn=%s, skip-cert-verify=false", name, server, port, uuidStr, password, sni, alpn[0])
		sbOutbound = M{
			"type": "tuic", "tag": name, "server": server, "server_port": port,
			"uuid": uuidStr, "password": password, "congestion_control": "cubic", "udp_relay_mode": "native",
			"tls": buildSBTLS(sni, alpn),
		}
		uri = fmt.Sprintf("tuic://%s:%s@%s:%d?congestion_control=cubic&udp_relay_mode=native&alpn=%s&sni=%s#%s",
			url.QueryEscape(uuidStr), url.QueryEscape(password),
			hostForURI(server), port,
			url.QueryEscape(alpn[0]), url.QueryEscape(sni), url.PathEscape(name))
	case "anytls":
		p = M{"name": name, "type": "anytls", "server": server, "port": port, "password": password, "sni": sni, "skip-cert-verify": false, "udp": true}
		if len(alpn) > 0 {
			p["alpn"] = alpn
		}
		surge = fmt.Sprintf("%s = anytls, %s, %d, password=%s, sni=%s, skip-cert-verify=false", name, server, port, password, sni)
		sbOutbound = M{
			"type": "anytls", "tag": name, "server": server, "server_port": port,
			"password": password, "tls": buildSBTLS(sni, alpn),
		}
		uri = fmt.Sprintf("anytls://%s@%s:%d?sni=%s#%s",
			url.QueryEscape(password), hostForURI(server), port, url.QueryEscape(sni), url.PathEscape(name))
	case "vless":
		p = M{"name": name, "type": "vless", "server": server, "port": port, "uuid": uuidStr, "udp": true}
		if flow != "" {
			p["flow"] = flow
		}
		sbOutbound = M{"type": "vless", "tag": name, "server": server, "server_port": port, "uuid": uuidStr}
		if flow != "" {
			sbOutbound["flow"] = flow
		}
		q := url.Values{"encryption": {"none"}}
		if flow != "" {
			q.Set("flow", flow)
		}
		if realityPub != "" {
			p["tls"] = true
			p["client-fingerprint"] = "chrome"
			if sni != "" {
				p["servername"] = sni
				q.Set("sni", sni)
			}
			ro := M{"public-key": realityPub}
			if realitySID != "" {
				ro["short-id"] = realitySID
				q.Set("sid", realitySID)
			}
			p["reality-opts"] = ro
			sbReality := M{"enabled": true, "public_key": realityPub}
			if realitySID != "" {
				sbReality["short_id"] = realitySID
			}
			sbOutbound["tls"] = M{
				"enabled":     true,
				"server_name": sni,
				"utls":        M{"enabled": true, "fingerprint": "chrome"},
				"reality":     sbReality,
			}
			q.Set("security", "reality")
			q.Set("pbk", realityPub)
			q.Set("fp", "chrome")
		} else if tlsEnabled {
			p["tls"] = true
			p["skip-cert-verify"] = false
			if sni != "" {
				p["servername"] = sni
				q.Set("sni", sni)
			}
			if len(alpn) > 0 {
				p["alpn"] = alpn
			}
			sbOutbound["tls"] = buildSBTLS(sni, alpn)
			q.Set("security", "tls")
		} else {
			q.Set("security", "none")
		}
		applyMihomoTransport(p, trType, trPath, trHost, trSvc)
		if sbTr := buildSBTransport(trType, trPath, trHost, trSvc); sbTr != nil {
			sbOutbound["transport"] = sbTr
		}
		appendTransportParams(q, trType, trPath, trHost, trSvc)
		uri = fmt.Sprintf("vless://%s@%s:%d?%s#%s", url.QueryEscape(uuidStr), hostForURI(server), port, q.Encode(), url.PathEscape(name))
	case "vmess":
		p = M{"name": name, "type": "vmess", "server": server, "port": port, "uuid": uuidStr, "alterId": 0, "cipher": "auto", "udp": true}
		sbOutbound = M{"type": "vmess", "tag": name, "server": server, "server_port": port, "uuid": uuidStr, "security": "auto", "alter_id": 0}
		surgeLine := fmt.Sprintf("%s = vmess, %s, %d, username=%s, vmess-aead=true", name, server, port, uuidStr)
		if tlsEnabled {
			p["tls"] = true
			p["skip-cert-verify"] = false
			if sni != "" {
				p["servername"] = sni
				surgeLine += fmt.Sprintf(", tls=true, sni=%s, skip-cert-verify=false", sni)
			} else {
				surgeLine += ", tls=true, skip-cert-verify=false"
			}
			if len(alpn) > 0 {
				p["alpn"] = alpn
			}
			sbOutbound["tls"] = buildSBTLS(sni, alpn)
		}
		applyMihomoTransport(p, trType, trPath, trHost, trSvc)
		if sbTr := buildSBTransport(trType, trPath, trHost, trSvc); sbTr != nil {
			sbOutbound["transport"] = sbTr
		}
		if trType == "ws" {
			surgeLine += fmt.Sprintf(", ws=true, ws-path=%s", trPath)
			if trHost != "" {
				surgeLine += fmt.Sprintf(", ws-headers=Host:%s", trHost)
			}
		}
		surge = surgeLine
		vmessNet := trType
		if vmessNet == "" {
			vmessNet = "tcp"
		}
		vmessHost, vmessPath := trHost, trPath
		if vmessNet == "grpc" {
			vmessPath = trSvc
		}
		tlsFlag := ""
		if tlsEnabled {
			tlsFlag = "tls"
		}
		vmJSON := canonical(M{"v": "2", "ps": name, "add": server, "port": port, "id": uuidStr, "aid": 0, "scy": "auto", "net": vmessNet, "type": "none", "host": vmessHost, "path": vmessPath, "tls": tlsFlag, "sni": sni})
		uri = "vmess://" + base64.StdEncoding.EncodeToString(vmJSON)
	case "trojan":
		p = M{"name": name, "type": "trojan", "server": server, "port": port, "password": password, "skip-cert-verify": false, "udp": true}
		if sni != "" {
			p["sni"] = sni
		}
		if len(alpn) > 0 {
			p["alpn"] = alpn
		}
		applyMihomoTransport(p, trType, trPath, trHost, trSvc)
		surgeLine := fmt.Sprintf("%s = trojan, %s, %d, password=%s", name, server, port, password)
		if sni != "" {
			surgeLine += ", sni=" + sni
		}
		surgeLine += ", skip-cert-verify=false"
		if trType == "ws" {
			surgeLine += fmt.Sprintf(", ws=true, ws-path=%s", trPath)
			if trHost != "" {
				surgeLine += fmt.Sprintf(", ws-headers=Host:%s", trHost)
			}
		}
		surge = surgeLine
		sbOutbound = M{"type": "trojan", "tag": name, "server": server, "server_port": port, "password": password}
		if tlsEnabled || sni != "" {
			sbOutbound["tls"] = buildSBTLS(sni, alpn)
		}
		if sbTr := buildSBTransport(trType, trPath, trHost, trSvc); sbTr != nil {
			sbOutbound["transport"] = sbTr
		}
		q := url.Values{}
		if sni != "" {
			q.Set("sni", sni)
		}
		if trType != "" {
			appendTransportParams(q, trType, trPath, trHost, trSvc)
		}
		rawQ := q.Encode()
		if rawQ != "" {
			uri = fmt.Sprintf("trojan://%s@%s:%d?%s#%s", url.QueryEscape(password), hostForURI(server), port, rawQ, url.PathEscape(name))
		} else {
			uri = fmt.Sprintf("trojan://%s@%s:%d#%s", url.QueryEscape(password), hostForURI(server), port, url.PathEscape(name))
		}
	case "hysteria2":
		p = M{"name": name, "type": "hysteria2", "server": server, "port": port, "password": password, "sni": sni, "skip-cert-verify": false, "udp": true}
		if len(alpn) > 0 {
			p["alpn"] = alpn
		}
		if upMbps > 0 {
			p["up"] = fmt.Sprintf("%d Mbps", upMbps)
		}
		if downMbps > 0 {
			p["down"] = fmt.Sprintf("%d Mbps", downMbps)
		}
		if obfsType != "" {
			p["obfs"] = obfsType
			if obfsPassword != "" {
				p["obfs-password"] = obfsPassword
			}
		}
		surgeLine := fmt.Sprintf("%s = hysteria2, %s, %d, password=%s, sni=%s, skip-cert-verify=false", name, server, port, password, sni)
		if downMbps > 0 {
			surgeLine += fmt.Sprintf(", download-bandwidth=%d", downMbps)
		}
		if obfsType == "salamander" && obfsPassword != "" {
			surgeLine += fmt.Sprintf(", obfs=salamander, obfs-password=%s", obfsPassword)
		}
		surge = surgeLine
		sbOutbound = M{"type": "hysteria2", "tag": name, "server": server, "server_port": port, "password": password, "tls": buildSBTLS(sni, alpn)}
		if upMbps > 0 {
			sbOutbound["up_mbps"] = upMbps
		}
		if downMbps > 0 {
			sbOutbound["down_mbps"] = downMbps
		}
		if obfsType != "" {
			obfsObj := M{"type": obfsType}
			if obfsPassword != "" {
				obfsObj["password"] = obfsPassword
			}
			sbOutbound["obfs"] = obfsObj
		}
		q := url.Values{"sni": {sni}}
		if obfsType != "" {
			q.Set("obfs", obfsType)
			if obfsPassword != "" {
				q.Set("obfs-password", obfsPassword)
			}
		}
		uri = fmt.Sprintf("hysteria2://%s@%s:%d?%s#%s", url.QueryEscape(password), hostForURI(server), port, q.Encode(), url.PathEscape(name))
	case "shadowsocks":
		if method == "" {
			method = "2022-blake3-aes-128-gcm"
		}
		clientPass := password
		if serverPassword != "" {
			clientPass = serverPassword + ":" + password
		}
		p = M{"name": name, "type": "ss", "server": server, "port": port, "cipher": method, "password": clientPass, "udp": true}
		surge = fmt.Sprintf("%s = ss, %s, %d, encrypt-method=%s, password=%s, udp-relay=true", name, server, port, method, clientPass)
		sbOutbound = M{"type": "shadowsocks", "tag": name, "server": server, "server_port": port, "method": method, "password": clientPass}
		userInfoEnc := base64.RawURLEncoding.EncodeToString([]byte(method + ":" + clientPass))
		uri = fmt.Sprintf("ss://%s@%s:%d#%s", userInfoEnc, hostForURI(server), port, url.PathEscape(name))
	default:
		fail("SUBSCRIPTION_INVALID", "协议不受支持")
	}
	return p, sbOutbound, uri, alpn, surge
}
