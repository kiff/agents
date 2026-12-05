package logsafe

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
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

// An AWS call says its service, operation, status and AWS's own code, never
// AWS's message, which can quote an item's values.
func TestWhySaysAnAWSCallsCodes(t *testing.T) {
	api := &smithy.GenericAPIError{Code: "ValidationException", Message: "One or more parameter values were invalid: " + message}
	resp := &awshttp.ResponseError{ResponseError: &smithyhttp.ResponseError{Response: &smithyhttp.Response{Response: &http.Response{StatusCode: 400}}, Err: api}}
	err := fmt.Errorf("dynamodb: putting the run: %w", &smithy.OperationError{ServiceID: "DynamoDB", OperationName: "PutItem", Err: resp})
	why := Why(err)
	for _, want := range []string{"aws:DynamoDB.PutItem", "http:400", "aws_code:ValidationException"} {
		if !strings.Contains(why, want) {
			t.Errorf("%q doesn't say %s", why, want)
		}
	}
	if strings.Contains(why, "invoice") || strings.Contains(why, "invalid") {
		t.Errorf("%q carries AWS's message", why)
	}
}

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

func TestCappedCutsAtACharacter(t *testing.T) {
	err := errors.New(strings.Repeat("é", 200))
	got := Capped(err, 301)
	if !strings.HasSuffix(got, "…") || len(got) > 301+len("…") || !strings.HasPrefix(got, "éé") {
		t.Errorf("%q", got)
	}
	if strings.Contains(strings.TrimSuffix(got, "…"), "�") {
		t.Error("cut inside a character")
	}
	if Capped(errors.New("short"), 300) != "short" || Capped(nil, 3) != "" {
		t.Error("a short error isn't kept whole")
	}
}
