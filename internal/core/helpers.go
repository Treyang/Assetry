package core

import (
	"fmt"
	"strings"
	"sync"
)

type tryErr struct{ err error }

func catchErr(errp *error) {
	if r := recover(); r != nil {
		if te, ok := r.(tryErr); ok {
			*errp = te.err
			return
		}
		panic(r)
	}
}
func check(err error) {
	if err != nil {
		panic(tryErr{err})
	}
}
func checkf(err error, format string, args ...any) {
	if err != nil {
		panic(tryErr{fmt.Errorf(format+": %w", append(args, err)...)})
	}
}
func must[T any](v T, err error) T { check(err); return v }
func mustWrap[T any](v T, err error) func(string, ...any) T {
	return func(format string, args ...any) T { checkf(err, format, args...); return v }
}
func fail(msg string)                  { panic(tryErr{fmt.Errorf("%s", msg)}) }
func failf(format string, args ...any) { panic(tryErr{fmt.Errorf(format, args...)}) }
func guard(bad bool, msg string) {
	if bad {
		fail(msg)
	}
}
func guardf(bad bool, format string, args ...any) {
	if bad {
		failf(format, args...)
	}
}
func pick[T any](cond bool, a, b T) T {
	if cond {
		return a
	}
	return b
}
func trim(s string) string { return strings.TrimSpace(s) }
func withLock[T any](mu *sync.Mutex, fn func() T) T {
	mu.Lock()
	defer mu.Unlock()
	return fn()
}
func doLock(mu *sync.Mutex, fn func()) {
	mu.Lock()
	defer mu.Unlock()
	fn()
}
func nonNilMap[K comparable, V any](m map[K]V) map[K]V {
	if m == nil {
		return map[K]V{}
	}
	return m
}
func setOrDel[K comparable](m map[K]any, k K, v string) {
	if v == "" {
		delete(m, k)
	} else {
		m[k] = v
	}
}
