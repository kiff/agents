package logsafe

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// message is text a person wrote, the kind an error can quote.
const message = "Hi Anna, the invoice for 12 rue Exemple is attached, call me on +33 6 12 34 56 78"

func TestWhyNeverCarriesAnErrorsWords(t *testing.T) {
	sentinel := Register(errors.New("store: changed meanwhile"), "store.conflict")
	cases := map[string]error{
		"wrapped":         fmt.Errorf("model: the turn %q failed: %w", message, context.DeadlineExceeded),
		"joined":          errors.Join(errors.New(message), fmt.Errorf("again: %w", sentinel)),
		"plain":           errors.New(message),
		"a type of words": wordsError{message},
	}
	for name, err := range cases {
		why := Why(err)
		for _, w := range strings.Fields(message) {
			if len(w) > 2 && strings.Contains(why, strings.Trim(w, ",")) {
				t.Errorf("%s: %q carries %q of the message", name, why, w)
			}
		}
		if strings.ContainsAny(why, " \t\n\"'") && strings.Contains(why, ",") {
			t.Errorf("%s: %q has words in it", name, why)
		}
	}
	if got := Why(cases["wrapped"]); got != "deadline" {
		t.Errorf("wrapped: %q, want the sentinel alone", got)
	}
	if got := Why(cases["joined"]); got != "*errors.errorString store.conflict" {
		t.Errorf("joined: %q", got)
	}
	if got := Why(cases["a type of words"]); got != "logsafe.wordsError" {
		t.Errorf("a type of words: %q", got)
	}
	if Why(nil) != "" {
		t.Error("nil has a why")
	}
}

type wordsError struct{ s string }

func (e wordsError) Error() string { return e.s }

// A method another type could have is never trusted for words: an error
// of our own with an ErrorCode, a Service or an Operation that return text
// says only its type.
func TestWhyTrustsNoMethodThatReturnsText(t *testing.T) {
	why := Why(fmt.Errorf("call: %w", coder{}))
	if why != "logsafe.coder" {
		t.Errorf("%q", why)
	}
	if got := Why(fmt.Errorf("kiff: %w", statusError{503})); got != "logsafe.statusError http:503" {
		t.Errorf("%q", got)
	}
}

type coder struct{}

func (coder) Error() string     { return message }
func (coder) ErrorCode() string { return message }
func (coder) Service() string   { return message }
func (coder) Operation() string { return message }

type statusError struct{ status int }

func (e statusError) Error() string       { return message }
func (e statusError) HTTPStatusCode() int { return e.status }

func TestWhyIsBounded(t *testing.T) {
	err := errors.New("x")
	for i := 0; i < 100; i++ {
		err = fmt.Errorf("%w", wrapType{err, i})
	}
	if got := Why(err); len(got) > MaxWhy {
		t.Errorf("%d bytes", len(got))
	}
	if got := clean("a b\"c\nd" + strings.Repeat("x", 200)); strings.ContainsAny(got, " \"\n") || len(got) > 80 {
		t.Errorf("clean let %q through", got)
	}
}

type wrapType struct {
	err error
	n   int
}

func (w wrapType) Error() string { return w.err.Error() }
func (w wrapType) Unwrap() error { return w.err }

func TestPanicSaysWhatItIs(t *testing.T) {
	if got := Panic(message); got != "string" {
		t.Errorf("%q", got)
	}
	if got := Panic(fmt.Errorf("%q: %w", message, context.Canceled)); got != "canceled" {
		t.Errorf("%q", got)
	}
}
