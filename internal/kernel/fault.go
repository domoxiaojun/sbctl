// Package kernel provides zero-dependency error boundaries, strict JSON codecs,
// value extractors, and cross-platform atomic filesystem/locking primitives.
package kernel

import (
	"errors"
	"runtime"
)

type M = map[string]any

type Fault struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"-"`
}

func (f *Fault) Error() string { return f.Code + ": " + f.Message }

func Fail(code, message string, status ...int) {
	s := 400
	if len(status) > 0 {
		s = status[0]
	}
	panic(&Fault{Code: code, Message: message, Status: s})
}

func Check(err error) {
	if err != nil {
		panic(err)
	}
}

// Attempt is the boundary for a complete operation. Database/file helpers abort
// by raising an error; deferred transaction cleanup always runs before recovery.
// Runtime panics are never disguised as a domain error.
func Attempt(fn func()) (err error) {
	defer func() {
		if p := recover(); p != nil {
			if _, ok := p.(runtime.Error); ok {
				panic(p)
			}
			if e, ok := p.(error); ok {
				err = e
			} else {
				panic(p)
			}
		}
	}()
	fn()
	return
}

func PublicFault(err error) *Fault {
	var f *Fault
	if errors.As(err, &f) {
		return f
	}
	return &Fault{Code: "SERVICE_ERROR", Message: "服务暂不可用，请查看运维状态", Status: 503}
}
