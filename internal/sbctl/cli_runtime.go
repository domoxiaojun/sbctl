package sbctl

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func stdin(limit int) []byte {
	b, e := io.ReadAll(io.LimitReader(os.Stdin, int64(limit+1)))
	check(e)
	if len(b) > limit {
		fail("INPUT_TOO_LARGE", "输入超过大小限制")
	}
	return b
}

// Persist the private output before committing a password change. If the
// process dies in between, an unused file may remain, but an already committed
// password is never lost. Retry with a new path after checking the account.
func applyAdminPassword(path string, apply func(string)) {
	if path == "" {
		apply(strings.TrimSuffix(string(stdin(8192)), "\n"))
		return
	}
	parent := filepath.Dir(path)
	check(os.MkdirAll(parent, 0700))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		fail("PASSWORD_FILE_EXISTS", "密码文件已存在，请指定新的路径")
	}
	check(err)
	defer f.Close()
	created, err := f.Stat()
	check(err)
	applied := false
	defer func() {
		if !applied {
			if current, err := os.Lstat(path); err == nil && os.SameFile(created, current) {
				_ = os.Remove(path)
			}
		}
	}()
	password := token(24)
	_, err = f.WriteString(password + "\n")
	check(err)
	check(f.Sync())
	check(f.Close())
	syncBackupDir(parent)
	apply(password)
	applied = true
}

func emit(v any) { _, e := os.Stdout.Write(append(canonical(v), '\n')); check(e) }
func argsFor(name string, args []string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}
func parsed(f *flag.FlagSet, args []string, n int) {
	if err := f.Parse(args); err != nil || f.NArg() != n {
		fail("CLI_USAGE", "命令参数无效，请运行 help")
	}
}
func stopped(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-timer.C:
		return false
	}
}
func serving(ctx context.Context, address string, handler http.Handler) {
	servingWithRetry(ctx, address, handler, 1, 0)
}

func listenWithRetry(ctx context.Context, address string, attempts int, delay time.Duration) net.Listener {
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		ln, err := net.Listen("tcp", address)
		if err == nil {
			return ln
		}
		lastErr = err
		if i+1 < attempts && stopped(ctx, delay) {
			break
		}
	}
	check(lastErr)
	return nil
}

func servingWithRetry(ctx context.Context, address string, handler http.Handler, attempts int, delay time.Duration) {
	ln := listenWithRetry(ctx, address, attempts, delay)
	server := &http.Server{Addr: address, Handler: handler, BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	done := make(chan struct{})
	stoppedServing := make(chan struct{})
	go func() {
		defer close(stoppedServing)
		select {
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			_ = server.Shutdown(shutdown)
		case <-done:
		}
	}()
	err := server.Serve(ln)
	close(done)
	<-stoppedServing
	if err != nil && err != http.ErrServerClosed {
		check(err)
	}
}
func mainBoundary(fn func(context.Context)) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := Attempt(func() { fn(ctx) }); err != nil {
		f := PublicFault(err)
		fmt.Fprintln(os.Stderr, f.Code+": "+f.Message)
		return 1
	}
	return 0
}
