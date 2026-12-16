// Package reqlog writes one line per API request once it's answered: its W3C
// trace (trace.go), the route pattern the mux matched, never the path, its
// status and how long it took. Before it, kiff/agents wrote no line for a
// request at all, so a call from tafs cloud couldn't be followed here.
package reqlog

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

// Msg is the line's message, for a log filter: { $.msg = "agents_request" }.
const Msg = "agents_request"

// quiet are the routes not logged: health checks say nothing about a request.
var quiet = map[string]bool{"GET /health": true}

// Wrap logs each request h answers, and puts the request's trace in its
// context for the calls it makes to our next service (Onward).
func Wrap(h http.Handler, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		tr := traceOf(r)
		r = r.WithContext(context.WithValue(r.Context(), traceKey{}, tr))
		sw := &statusWriter{ResponseWriter: w}
		h.ServeHTTP(sw, r)
		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		if quiet[route] || logger == nil {
			return
		}
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		attrs := []slog.Attr{slog.String("trace", tr.ID), slog.String("span", tr.Span)}
		if tr.Parent != "" {
			attrs = append(attrs, slog.String("parent", tr.Parent))
		}
		logger.LogAttrs(r.Context(), slog.LevelInfo, Msg, append(attrs,
			slog.String("route", route),
			slog.Int("status", status),
			slog.Int64("ms", time.Since(start).Milliseconds()))...)
	})
}

// statusWriter keeps the status the handler answered with.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// Flush keeps a stream flushing through the writer.
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the writer underneath.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }
