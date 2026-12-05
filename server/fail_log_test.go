package server

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A request that fails on an error quoting a message's text logs a fixed
// code and what the error is, never its words; the caller gets the fixed
// answer it always did.
func TestAFailedRequestNeverLogsTheErrorsWords(t *testing.T) {
	const text = "Hi Anna, the invoice for 12 rue Exemple is attached"
	var logs bytes.Buffer
	s := &Server{Log: slog.New(slog.NewJSONHandler(&logs, nil))}
	for _, err := range []error{
		fmt.Errorf("runner: the turn %q: %w", text, errors.New("model: overloaded")),
		fmt.Errorf("%w: %s", ErrUnauthorized, text),
	} {
		logs.Reset()
		w := httptest.NewRecorder()
		s.fail(w, httptest.NewRequest(http.MethodPost, "/agents/a/runs", nil), err)
		if logs.Len() == 0 {
			t.Fatalf("%d: nothing logged", w.Code)
		}
		if strings.Contains(logs.String(), "invoice") || strings.Contains(logs.String(), "Anna") {
			t.Errorf("the log carries the message: %s", logs.String())
		}
		if strings.Contains(w.Body.String(), "invoice") {
			t.Errorf("the answer carries the message: %s", w.Body.String())
		}
		if !strings.Contains(logs.String(), `"code":`) || !strings.Contains(logs.String(), `"err":"`) {
			t.Errorf("the log doesn't say what failed: %s", logs.String())
		}
	}
}
