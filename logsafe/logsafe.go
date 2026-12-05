// Package logsafe is what of an error a log line may hold. An error's words
// can quote what passed through the code that made it: a message, a mail, a
// vendor's answer, a person's data. So a log line never carries them: Why
// says what an error is from code alone, the known sentinels it wraps, the
// types it's made of and, for an AWS call, the service, operation, status
// and AWS's own error code.
package logsafe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"unicode/utf8"
)

// MaxWhy is the most Why returns, in bytes.
const MaxWhy = 300

// MaxWords is the most of an error's words a caller keeps with Capped, in
// bytes.
const MaxWords = 300

var (
	mu    sync.RWMutex
	known = map[error]string{
		context.Canceled:         "canceled",
		context.DeadlineExceeded: "deadline",
		io.EOF:                   "eof",
		io.ErrUnexpectedEOF:      "unexpected_eof",
		os.ErrNotExist:           "not_exist",
		os.ErrDeadlineExceeded:   "deadline",
		net.ErrClosed:            "net_closed",
	}
)

// Register names a sentinel error, so Why says code when err wraps it. code
// is the package's own fixed word, such as "run.conflict". It returns
// sentinel, so a package can register where it declares one.
func Register(sentinel error, code string) error {
	mu.Lock()
	defer mu.Unlock()
	known[sentinel] = clean(code)
	return sentinel
}

// Attr is the "err" attribute of a log line: Why(err).
func Attr(err error) slog.Attr { return slog.String("err", Why(err)) }

// Why says what err is without its words: each error in its chain, outermost
// first, as the code it was registered under or, if none, its Go type, with
// the wrappers fmt.Errorf and errors.Join make left out; then, for an AWS
// call, "aws:" with its service and operation, its HTTP status and AWS's
// error code. Only the characters of Go and AWS identifiers pass, and the
// whole is at most MaxWhy bytes. nil is "".
func Why(err error) string {
	if err == nil {
		return ""
	}
	var parts []string
	seen := map[string]bool{}
	add := func(p string) {
		if p = clean(p); p != "" && !seen[p] {
			seen[p] = true
			parts = append(parts, p)
		}
	}
	mu.RLock()
	walk(err, func(e error) {
		if code, ok := lookup(e); ok {
			add(code)
			return
		}
		switch t := fmt.Sprintf("%T", e); t {
		case "*fmt.wrapError", "*fmt.wrapErrors", "*errors.joinError":
		default:
			add(t)
		}
	}, 0)
	mu.RUnlock()
	// The AWS SDK's errors, by the methods they have, so this package stays
	// on the standard library: smithy.OperationError, the transport's
	// ResponseError and smithy.APIError.
	var op interface {
		Service() string
		Operation() string
	}
	if errors.As(err, &op) {
		add("aws:" + op.Service() + "." + op.Operation())
	}
	var resp interface{ HTTPStatusCode() int }
	if errors.As(err, &resp) {
		add(fmt.Sprintf("http:%d", resp.HTTPStatusCode()))
	}
	var api interface{ ErrorCode() string }
	if errors.As(err, &api) {
		add("aws_code:" + api.ErrorCode())
	}
	why := strings.Join(parts, " ")
	if len(why) > MaxWhy {
		why = why[:MaxWhy] // only ASCII passes clean
	}
	return why
}

// lookup is e's registered code. A sentinel is compared as errors.Is
// compares: by ==, when its type can be.
func lookup(e error) (code string, ok bool) {
	defer func() {
		if recover() != nil {
			code, ok = "", false
		}
	}()
	code, ok = known[e]
	return code, ok
}

// walk calls f on err and each error it wraps, depth first.
func walk(err error, f func(error), depth int) {
	if err == nil || depth > 32 {
		return
	}
	f(err)
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		walk(u.Unwrap(), f, depth+1)
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			walk(e, f, depth+1)
		}
	}
}

// clean keeps only what a Go type, a package's code or an AWS identifier is
// made of, at most 80 bytes of it.
func clean(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < utf8.RuneSelf && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_.*:/[]-", r)) {
			b.WriteRune(r)
			if b.Len() == 80 {
				break
			}
		}
	}
	return b.String()
}

// Capped is err's words, at most n bytes of them, cut at a character. Only
// for an error whose words come from a source the caller names and wants in
// the log, never one that could carry a message's text: everywhere else,
// Why.
func Capped(err error, n int) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
