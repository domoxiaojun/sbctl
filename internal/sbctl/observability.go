package sbctl

import (
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
)

var (
	loggerOnce sync.Once
	appLogger  *slog.Logger
	bearerRE   = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	tokenQP    = regexp.MustCompile(`(?i)([?&](?:token|key|secret|password|code)=)[^&\s]+`)
)

func getLogger() *slog.Logger {
	loggerOnce.Do(func() {
		appLogger = buildLogger()
	})
	return appLogger
}

func buildLogger() *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SBCTL_LOG_LEVEL"))) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: level}
	format := strings.ToLower(strings.TrimSpace(os.Getenv("SBCTL_LOG_FORMAT")))
	if format == "text" {
		return slog.New(slog.NewTextHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, opts))
}

func sanitizeLogPath(rawPath string) string {
	if rawPath == "/s" || strings.HasPrefix(rawPath, "/s/") {
		rest := strings.TrimPrefix(rawPath, "/s")
		rest = strings.TrimPrefix(rest, "/")
		if rest == "" {
			return "/s/[redacted]"
		}
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			suffix := rest[idx+1:]
			if len(suffix) > 64 {
				suffix = suffix[:64]
			}
			return "/s/[redacted]/" + suffix
		}
		return "/s/[redacted]"
	}
	if len(rawPath) > 256 {
		return rawPath[:256]
	}
	return rawPath
}

func sanitizeErrorMessage(raw string) string {
	s := bearerRE.ReplaceAllString(raw, "${1}[redacted]")
	s = tokenQP.ReplaceAllString(s, "${1}[redacted]")
	if len(s) > 1024 {
		s = s[:1024]
	}
	return s
}

func logInternalError(component string, err error, attrs ...any) {
	if err == nil {
		return
	}
	globalMetrics.incBgError(component)
	f := PublicFault(err)
	fields := make([]any, 0, len(attrs)+6)
	fields = append(fields, "component", component, "code", f.Code, "error", sanitizeErrorMessage(err.Error()))
	fields = append(fields, attrs...)
	getLogger().Error("internal_error", fields...)
}

func recoverRuntimePanic(component string) {
	if p := recover(); p != nil {
		globalMetrics.incBgError(component + "_panic")
		getLogger().Error(
			"goroutine_panic_recovered",
			"component", component,
			"panic", sanitizeErrorMessage(fmt.Sprint(p)),
			"stack", string(debug.Stack()),
		)
	}
}

type statusResponseWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *statusResponseWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += n
	return n, err
}

func (w *statusResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
