// Package anthropiclog is the Claude API's describer for logsafe: of a
// refused turn, its status, the API's error type, its request id and the
// field the API named, read from the SDK's own types and the start of the
// API's message, never the rest of it, which can quote what was sent. A turn
// Bedrock refused is read the same way from Bedrock's own shape: its
// x-amzn-requestid and x-amzn-errortype headers and a top-level message.
package anthropiclog

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	sdk "github.com/anthropics/anthropic-sdk-go"
)

// field is a request field as the API names it at the start of its message:
// "tools.3.custom.input_schema: …", "messages.2.content.0.image: …",
// "tools: …". Lower-case words and indexes joined by dots, nothing else.
var field = regexp.MustCompile(`^[a-z_]+(\.[a-z0-9_]+)*$`)

// awsType is the name Bedrock's x-amzn-errortype header starts with, before
// its first ":": "ValidationException", "ThrottlingException".
var awsType = regexp.MustCompile(`^[A-Za-z]{1,64}$`)

// requestID is a request id as either service gives it: letters, digits,
// "_" and "-" ("req_011C…", a UUID), nothing else.
var requestID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Parts says, of an error the Claude API answered, "anthropic:<status>",
// "anthropic_type:<type>", "anthropic_request:<id>" and
// "anthropic_field:<field>" (the field only when the API's message starts by
// naming one). Only a *sdk.Error is read. Where the Claude API's own type or
// request id is missing, Bedrock's headers stand in for them.
func Parts(err error) []string {
	var api *sdk.Error
	if !errors.As(err, &api) {
		return nil
	}
	parts := []string{fmt.Sprintf("anthropic:%d", api.StatusCode)}
	t := string(api.Type())
	if t == "" {
		t = bedrockType(api.Response)
	}
	if t != "" {
		parts = append(parts, "anthropic_type:"+t)
	}
	id := api.RequestID
	if id == "" && api.Response != nil {
		id = api.Response.Header.Get("x-amzn-requestid")
	}
	if requestID.MatchString(id) {
		parts = append(parts, "anthropic_request:"+id)
	}
	if f := fieldOf(api.RawJSON()); f != "" {
		parts = append(parts, "anthropic_field:"+f)
	}
	return parts
}

// bedrockType is the name Bedrock's x-amzn-errortype header starts with, or
// "" without one.
func bedrockType(res *http.Response) string {
	if res == nil {
		return ""
	}
	name, _, _ := strings.Cut(res.Header.Get("x-amzn-errortype"), ":")
	if !awsType.MatchString(name) {
		return ""
	}
	return name
}

// fieldOf is the field the API's message starts with, before its first ": ",
// or "" when it starts any other way. The message is the Claude API's
// error.message, or Bedrock's top-level message.
func fieldOf(raw string) string {
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(raw), &body) != nil {
		return ""
	}
	msg := body.Error.Message
	if msg == "" {
		msg = body.Message
	}
	name, _, found := strings.Cut(msg, ": ")
	if !found || len(name) > 80 || !field.MatchString(name) {
		return ""
	}
	return name
}
