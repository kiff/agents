// Package probe holds the log calls guard_test.go must flag, each marked
// so at its end, and those it must let through, marked ok.
package probe

import (
	"context"
	"fmt"
	"log"
	"log/slog"

	"github.com/kiff/agents/logsafe"
)

type result struct{ Err error }

type refusal struct{ Why string }

func (r refusal) Error() string { return r.Why + ": refused" }

type apiError struct{ msg string }

func (e apiError) Error() string        { return "api: " + e.msg }
func (e apiError) ErrorMessage() string { return e.msg }
func (e apiError) ErrorCode() int       { return 400 }

type described struct{ Text string }

func describe(err error) described { return described{err.Error()} }

func calls(ctx context.Context, lg *slog.Logger, err, rerr, cause error, r result, rf refusal, v any, ae apiError) {
	lg.Warn("a", slog.String("err", err.Error()))               // flag
	lg.Warn("b", slog.Any("err", err))                          // flag
	lg.Warn("c", "err", fmt.Sprint(err))                        // flag
	lg.Warn("d", "err", rerr)                                   // flag
	lg.Warn("e", "err", r.Err)                                  // flag
	lg.Log(ctx, slog.LevelWarn, "f", "err", err)                // flag
	lg.Warn("g", "cause", cause)                                // flag
	lg.Warn("h", "err", err)                                    // flag
	lg.LogAttrs(ctx, slog.LevelWarn, "i", slog.Any("err", err)) // flag
	lg.Warn("j", "err", err.Error()[:3])                        // flag
	slog.Error("k", "err", err)                                 // flag
	log.Printf("l: %v", err)                                    // flag
	lg.Warn("m", "err", fmt.Sprintf("%v", wrap(err)))           // flag
	lg.Warn("n", logsafe.Attr(err))                             // ok
	lg.Warn("o", "why", logsafe.Why(err))                       // ok
	lg.Warn("r", "panic", logsafe.Panic(err))                   // ok
	lg.Warn("t", "err", describe(err).Text)                     // flag
	warn := lg.Warn                                             // flag
	warn("u", "x", 1)
	lg.Warn("w", "r", r)               // flag
	lg.Warn("x", "rp", &r)             // flag
	lg.Warn("y", "all", []result{r})   // flag
	lg.Warn("p", "failed", err != nil) // ok
	lg.Warn("z", "why", rf.Why)        // ok: an error's own field, a stated limit
	lg.Warn("q", "v", v)               // ok: a value typed any, a stated limit
	lg.With("err", err).Warn("q1")     // flag
	slog.SetDefault(lg.With("e", err)) // flag
	a := slog.Any("err", err)          // flag
	lg.Warn("q2", a)
	args := []any{"err", err}
	lg.Warn("q3", args...) // flag
	more := []any{"tool", "x"}
	more = append(more, "e", err)
	lg.Warn("q5", more...)                  // flag
	lg.Warn("q4", "msg", ae.ErrorMessage()) // flag
	lg.Warn("q6", "code", ae.ErrorCode())   // ok: an int, not words
	clean := []any{"tool", "x"}
	clean = append(clean, "n", 1)
	lg.Warn("q7", clean...) // ok
}

func wrap(err error) error { return fmt.Errorf("again: %w", err) }
