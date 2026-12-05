// Package logsafe is what of an error a log line may hold. An error's words
// can quote what passed through the code that made it: a message, a mail, a
// vendor's answer, a person's data. So a log line never carries them: Why
// says what an error is from code alone, the known sentinels it wraps, the
// types it's made of, an HTTP status and what an adapter's describer adds
// (logsafe/awslog: an AWS call's service, operation and AWS's error code).
//
// Why is safe because of where its parts come from, not because of its
// filter: clean drops spaces and punctuation but keeps letters, so free
// text would pass with its words run together. Every part is chosen by
// code: a registered code, a Go type, an int, or what a describer reads
// from an SDK's own types.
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

var describers []func(error) []string

// Describe adds a describer: from an error, parts Why adds after its types.
// An adapter's own, matching its SDK's error types exactly (never by a
// method another type could have), registered in cmd/ before the first log
// line. Each part passes clean like the rest.
func Describe(d func(error) []string) {
	mu.Lock()
	defer mu.Unlock()
	describers = append(describers, d)
}

// Attr is the "err" attribute of a log line: Why(err).
func Attr(err error) slog.Attr { return slog.String("err", Why(err)) }

// Why says what err is without its words: each error in its chain, outermost
// first, as the code it was registered under or, if none, its Go type, with
// the wrappers fmt.Errorf and errors.Join make left out; then "http:" and a
// status any error in it carries, and what the describers add. Only the characters of Go and AWS identifiers pass, and the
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
	// A status is a number, whatever error carries it: KIFF's answers
	// (tool/kiff.AnswerError), the AWS SDK's transport errors.
	var status interface{ HTTPStatusCode() int }
	if errors.As(err, &status) {
		add(fmt.Sprintf("http:%d", status.HTTPStatusCode()))
	}
	mu.RLock()
	for _, d := range describers {
		for _, p := range d(err) {
			add(p)
		}
	}
	mu.RUnlock()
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

// Panic says what a recovered panic value is: Why for an error, its Go type
// for anything else. A panic value can be an error quoting a message, or
// one built from a request.
func Panic(p any) string {
	if err, ok := p.(error); ok {
		return Why(err)
	}
	return clean(fmt.Sprintf("%T", p))
}
