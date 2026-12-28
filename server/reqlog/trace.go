package reqlog

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"regexp"
)

// A request's W3C trace: the
// trace id the caller sent in `traceparent`, or a new one, with this hop's own
// span id. It's a label for following one request across our own services,
// never an authority: nothing authorizes, deduplicates or looks anything up by
// it, and no run, card or call is found by it.
//
// Only the header's W3C shape is taken: version 00, a 32-hex trace id and a
// 16-hex parent id, neither all zeros, and 2-hex flags. Anything else is
// dropped and a new trace is made; the raw header is never logged or kept.
// `tracestate` and `baggage` are never read.
type Trace struct {
	ID     string // 32 lowercase hex
	Span   string // this hop's span id, 16 lowercase hex
	Parent string // the caller's span id; empty when the trace began here
}

// Header is the trace's `traceparent` for a call to our next service, with
// this hop's span as the parent.
func (t Trace) Header() string { return "00-" + t.ID + "-" + t.Span + "-01" }

var traceparent = regexp.MustCompile(`^00-([0-9a-f]{32})-([0-9a-f]{16})-[0-9a-f]{2}$`)

// traceOf is the request's trace: the caller's, when its header has the W3C
// shape, else a new one.
func traceOf(r *http.Request) Trace { return parse(r.Header.Get("traceparent")) }

// parse is the trace a traceparent value continues, with a span of this hop's
// own, or a new trace when the value hasn't the W3C shape.
func parse(header string) Trace {
	if m := traceparent.FindStringSubmatch(header); m != nil && !allZero(m[1]) && !allZero(m[2]) {
		return Trace{ID: m[1], Span: newID(8), Parent: m[2]}
	}
	return Trace{ID: newID(16), Span: newID(8)}
}

// Continue puts in ctx the trace a queued piece of work carried from the
// request that queued it (its Header), as a new span of that trace; a value
// without the W3C shape (none, or anything else) starts a new trace.
func Continue(ctx context.Context, header string) (context.Context, Trace) {
	t := parse(header)
	return context.WithValue(ctx, traceKey{}, t), t
}

func allZero(s string) bool {
	for _, c := range s {
		if c != '0' {
			return false
		}
	}
	return true
}

// newID is n random bytes as lowercase hex, never all zeros.
func newID(n int) string {
	b := make([]byte, n)
	for {
		if _, err := rand.Read(b); err == nil && !allZero(hex.EncodeToString(b)) {
			return hex.EncodeToString(b)
		}
	}
}

type traceKey struct{}

// TraceFrom is the trace Wrap gave the request ctx belongs to, if any.
func TraceFrom(ctx context.Context) (Trace, bool) {
	t, ok := ctx.Value(traceKey{}).(Trace)
	return t, ok
}

// Onward is a transport that sends the request's trace on, for a client that
// calls our own next service (planque, kiff/agents, KIFF's own api) and no
// one else: a vendor's API, a model provider or a page never gets it. With no
// trace in the request's context, nothing is added.
//
// Test says that this server is the test stack's: every call then has StackHeader, since that stack asks production's KIFF and
// its refusals stand in the same log. It's a label for that log, and nothing is allowed by it.
type Onward struct {
	Base http.RoundTripper
	Test bool
}

// StackHeader is where a server of the test stack says so. Production's sends nothing.
const StackHeader = "KIFF-Caller-Stack"

func (o Onward) RoundTrip(r *http.Request) (*http.Response, error) {
	base := o.Base
	if base == nil {
		base = http.DefaultTransport
	}
	t, traced := TraceFrom(r.Context())
	if traced || o.Test {
		r = r.Clone(r.Context())
	}
	if traced {
		r.Header.Set("traceparent", t.Header())
	}
	if o.Test {
		r.Header.Set(StackHeader, "test")
	}
	return base.RoundTrip(r)
}
