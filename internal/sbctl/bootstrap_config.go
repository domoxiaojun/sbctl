package sbctl

import (
	"strings"
)

func initialNodeConfig(draft NodeDraft, options NodeBootstrapOptions) M {
	config := M{"outbounds": []M{{"type": "direct", "tag": "direct"}}}
	inbounds := []M{}
	host := draft.ServerName
	if host == "" {
		host = draft.PublicHost
	}
	certPath, keyPath := options.AnyTLS.containerCertPaths()
	if options.AnyTLS != nil && options.AnyTLS.Port > 0 {
		inbounds = append(inbounds, M{
			"type": "anytls", "tag": "anytls-in", "listen": "::", "listen_port": options.AnyTLS.Port, "users": []any{},
			"tls": M{"enabled": true, "server_name": host, "certificate_path": certPath, "key_path": keyPath, "alpn": []string{"http/1.1"}},
		})
	}
	applyTransport := func(in M, p BootstrapInboundPreset) {
		switch p.TransportType {
		case "ws", "httpupgrade":
			path := p.TransportPath
			if path == "" {
				path = "/"
			}
			in["transport"] = M{"type": p.TransportType, "path": path}
		case "grpc":
			svc := strings.TrimPrefix(p.TransportPath, "/")
			if svc == "" {
				svc = "sbctl-grpc"
			}
			in["transport"] = M{"type": "grpc", "service_name": svc}
		}
	}
	for _, p := range options.Presets {
		switch p.Protocol {
		case "vless_reality":
			inbounds = append(inbounds, M{
				"type": "vless", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "users": []any{},
				"tls": M{
					"enabled": true, "server_name": p.HandshakeServer,
					"reality": M{"enabled": true, "handshake": M{"server": p.HandshakeServer, "server_port": p.HandshakePort}, "private_key": p.PrivateKey, "short_id": []string{p.ShortID}},
				},
			})
		case "shadowsocks_2022":
			inbounds = append(inbounds, M{
				"type": "shadowsocks", "tag": p.Tag, "listen": "::", "listen_port": p.Port,
				"method": p.Method, "password": p.ServerPassword, "users": []any{},
			})
		case "tuic":
			inbounds = append(inbounds, M{
				"type": "tuic", "tag": p.Tag, "listen": "::", "listen_port": p.Port,
				"congestion_control": "bbr", "users": []any{},
				"tls": M{"enabled": true, "server_name": host, "certificate_path": certPath, "key_path": keyPath, "alpn": []string{"h3"}},
			})
		case "hysteria2":
			in := M{
				"type": "hysteria2", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "users": []any{},
				"tls": M{"enabled": true, "server_name": host, "certificate_path": certPath, "key_path": keyPath, "alpn": []string{"h3"}},
			}
			if p.UpMbps > 0 {
				in["up_mbps"] = p.UpMbps
			}
			if p.DownMbps > 0 {
				in["down_mbps"] = p.DownMbps
			}
			inbounds = append(inbounds, in)
		case "trojan":
			in := M{
				"type": "trojan", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "users": []any{},
				"tls": M{"enabled": true, "server_name": host, "certificate_path": certPath, "key_path": keyPath, "alpn": []string{"http/1.1"}},
			}
			applyTransport(in, p)
			inbounds = append(inbounds, in)
		case "vmess":
			in := M{"type": "vmess", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "users": []any{}}
			if options.AnyTLS != nil {
				in["tls"] = M{"enabled": true, "server_name": host, "certificate_path": certPath, "key_path": keyPath, "alpn": []string{"http/1.1"}}
			}
			applyTransport(in, p)
			inbounds = append(inbounds, in)
		}
	}
	if len(inbounds) > 0 {
		config["inbounds"] = inbounds
	}
	return config
}
