package run

import "context"

// trialKey keys a trial's mark on a context.
type trialKey struct{}

// Trial is a trial run's mark (kiff/tafs#107), on the context its tools are
// called with: set by the runner from the stored run, never by the model.
type Trial struct {
	// Draft is the KIFF draft whose Cards decide the trial's writes; empty
	// is the live Cards.
	Draft string
	// Run is the trial's run: KIFF counts its earlier allowed writes
	// toward the Cards' limits, as a live queue would.
	Run string
}

// WithTrial marks ctx as a trial's.
func WithTrial(ctx context.Context, t Trial) context.Context {
	return context.WithValue(ctx, trialKey{}, t)
}

// TrialFrom is the trial ctx is marked with, and whether it is one.
func TrialFrom(ctx context.Context) (Trial, bool) {
	t, ok := ctx.Value(trialKey{}).(Trial)
	return t, ok
}

// holdKey keys a hold's mark on a context.
type holdKey struct{}

// WithHold marks ctx so its calls ask KIFF to hold them for the owner
// (KIFF-Hold), whatever the Card allows: a run's kept calls, made at its end
// after one of its calls didn't go through (agent.keeps). Set by the
// runtime only, never from anything the model wrote. It only narrows: a call
// the Card refuses stays refused.
func WithHold(ctx context.Context) context.Context {
	return context.WithValue(ctx, holdKey{}, true)
}

// HoldFrom is whether ctx is marked to ask KIFF for a hold.
func HoldFrom(ctx context.Context) bool {
	h, _ := ctx.Value(holdKey{}).(bool)
	return h
}

// nobodyWaitsKey keys the mark of a call that nobody waits for.
type nobodyWaitsKey struct{}

// WithNobodyWaiting marks ctx so its calls tell KIFF that nobody waits for
// their answer (KIFF-Nobody-Waits): a schedule's check, and a set-up's first
// look. KIFF then makes only what the Cards let go with nobody asked, and
// opens no card for the rest. Set by the runtime only, never from anything
// the model wrote. It only narrows.
func WithNobodyWaiting(ctx context.Context) context.Context {
	return context.WithValue(ctx, nobodyWaitsKey{}, true)
}

// NobodyWaitsFrom is whether ctx is marked as a call nobody waits for.
func NobodyWaitsFrom(ctx context.Context) bool {
	n, _ := ctx.Value(nobodyWaitsKey{}).(bool)
	return n
}
