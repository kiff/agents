// Package anthropiclog is the Claude API's describer for logsafe: of a
// refused turn, its status, the API's error type, its request id and the
// field the API named, read from the SDK's own types and the start of the
// API's message, never the rest of it, which can quote what was sent.
package anthropiclog

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	sdk "github.com/anthropics/anthropic-sdk-go"
)

// field is a request field as the API names it at the start of its message:
// "tools.3.custom.input_schema: …", "messages.2.content.0.image: …",
// "tools: …". Lower-case words and indexes joined by dots, nothing else.
var field = regexp.MustCompile(`^[a-z_]+(\.[a-z0-9_]+)*$`)

// Parts says, of an error the Claude API answered, "anthropic:<status>",
// "anthropic_type:<type>", "anthropic_request:<id>" and
// "anthropic_field:<field>" (the field only when the API's message starts by
// naming one). Only a *sdk.Error is read.
func Parts(err error) []string {
	var api *sdk.Error
	if !errors.As(err, &api) {
		return nil
	}
	parts := []string{fmt.Sprintf("anthropic:%d", api.StatusCode)}
	if t := string(api.Type()); t != "" {
		parts = append(parts, "anthropic_type:"+t)
	}
	if api.RequestID != "" {
		parts = append(parts, "anthropic_request:"+api.RequestID)
	}
	if f := fieldOf(api.RawJSON()); f != "" {
		parts = append(parts, "anthropic_field:"+f)
	}
	return parts
}

// fieldOf is the field the API's message starts with, before its first ": ",
// or "" when it starts any other way.
func fieldOf(raw string) string {
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(raw), &body) != nil {
		return ""
	}
	name, _, found := strings.Cut(body.Error.Message, ": ")
	if !found || len(name) > 80 || !field.MatchString(name) {
		return ""
	}
	return name
}
