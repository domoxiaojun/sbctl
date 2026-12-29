package sbctl

import (
	"net/url"
	"strings"
)

func hostForURI(server string) string {
	if strings.Contains(server, ":") && !strings.HasPrefix(server, "[") {
		return "[" + server + "]"
	}
	return server
}
func buildSBTLS(sni string, alpn []string) M {
	tls := M{"enabled": true}
	if sni != "" {
		tls["server_name"] = sni
	}
	if len(alpn) > 0 {
		tls["alpn"] = alpn
	}
	return tls
}

func buildSBTransport(trType, trPath, trHost, trSvc string) M {
	if trType == "" {
		return nil
	}
	tr := M{"type": trType}
	switch trType {
	case "ws":
		if trPath != "" {
			tr["path"] = trPath
		}
		if trHost != "" {
			tr["headers"] = M{"Host": trHost}
		}
	case "grpc":
		if trSvc != "" {
			tr["service_name"] = trSvc
		}
	case "http":
		if trPath != "" {
			tr["path"] = trPath
		}
		if trHost != "" {
			tr["host"] = []string{trHost}
		}
	case "httpupgrade":
		if trPath != "" {
			tr["path"] = trPath
		}
		if trHost != "" {
			tr["host"] = trHost
		}
	}
	return tr
}

func applyMihomoTransport(p M, trType, trPath, trHost, trSvc string) {
	switch trType {
	case "ws":
		p["network"] = "ws"
		opts := M{}
		if trPath != "" {
			opts["path"] = trPath
		}
		if trHost != "" {
			opts["headers"] = M{"Host": trHost}
		}
		if len(opts) > 0 {
			p["ws-opts"] = opts
		}
	case "httpupgrade":
		p["network"] = "ws"
		opts := M{"v2ray-http-upgrade": true}
		if trPath != "" {
			opts["path"] = trPath
		}
		if trHost != "" {
			opts["headers"] = M{"Host": trHost}
		}
		p["ws-opts"] = opts
	case "grpc":
		p["network"] = "grpc"
		if trSvc != "" {
			p["grpc-opts"] = M{"grpc-service-name": trSvc}
		}
	case "http":
		p["network"] = "h2"
		opts := M{}
		if trPath != "" {
			opts["path"] = trPath
		}
		if trHost != "" {
			opts["host"] = []string{trHost}
		}
		if len(opts) > 0 {
			p["h2-opts"] = opts
		}
	}
}

func appendTransportParams(q url.Values, trType, trPath, trHost, trSvc string) {
	if trType == "" {
		q.Set("type", "tcp")
		return
	}
	q.Set("type", trType)
	if trPath != "" {
		q.Set("path", trPath)
	}
	if trHost != "" {
		q.Set("host", trHost)
	}
	if trSvc != "" {
		q.Set("serviceName", trSvc)
	}
}
