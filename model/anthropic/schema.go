package anthropic

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	sdk "github.com/anthropics/anthropic-sdk-go"
)

// rootRules are the keywords a tool's input_schema can't have at its root:
// the Claude API takes no oneOf, anyOf or allOf there, and Bedrock refuses
// the whole turn for one (ValidationException on tools.N.custom.input_schema).
// "not" goes with them: a root that is only a negation says nothing the model
// can follow.
var rootRules = []string{"oneOf", "anyOf", "allOf", "not"}

// rootValid takes out of schema the root keywords the API refuses, and says
// in one line what the ones it can read required. The tool's own server
// still checks every call against its whole schema, so a call that breaks a
// rule taken out is refused there, as any bad call is.
func rootValid(schema map[string]any) (note string) {
	var lines []string
	for _, k := range rootRules {
		v, ok := schema[k]
		if !ok {
			continue
		}
		delete(schema, k)
		if line := ruleLine(k, v); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, " ")
}

// ruleLine says a root oneOf or anyOf whose every branch only requires
// properties: "Give at least one of: set, add_steps." Any other rule is
// left to the tool's own check, unsaid.
func ruleLine(k string, v any) string {
	if k != "oneOf" && k != "anyOf" {
		return ""
	}
	branches, ok := v.([]any)
	if !ok || len(branches) == 0 {
		return ""
	}
	var names []string
	for _, b := range branches {
		m, ok := b.(map[string]any)
		if !ok || len(m) != 1 {
			return ""
		}
		req, ok := m["required"].([]any)
		if !ok || len(req) == 0 {
			return ""
		}
		var group []string
		for _, r := range req {
			s, ok := r.(string)
			if !ok || !argName.MatchString(s) {
				return ""
			}
			group = append(group, s)
		}
		names = append(names, strings.Join(group, " and "))
	}
	if k == "oneOf" {
		return "Give exactly one of: " + strings.Join(names, ", ") + "."
	}
	return "Give at least one of: " + strings.Join(names, ", ") + "."
}

// argName is an argument name the API takes.
var argName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

// toolIndex is the tool a refusal names: "tools.5.custom.input_schema: …"
// gives 5.
var toolIndex = regexp.MustCompile(`\btools\.(\d+)\.`)

// toolName is a tool's name as the API takes it.
var toolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// RefusedTool is a turn refused for one of its tools, with that tool's name:
// the API's words give only its place in the request.
type RefusedTool struct {
	Name string
	err  error
}

func (e *RefusedTool) Error() string { return e.err.Error() }
func (e *RefusedTool) Unwrap() error { return e.err }

// refusedTool wraps err with the name of the tool at the place the API's
// words name, when it is one of names.
func refusedTool(err error, names []string) error {
	var api *sdk.Error
	if !errors.As(err, &api) {
		return err
	}
	m := toolIndex.FindStringSubmatch(api.Error())
	if m == nil {
		return err
	}
	i, convErr := strconv.Atoi(m[1])
	if convErr != nil || i < 0 || i >= len(names) || !toolName.MatchString(names[i]) {
		return err
	}
	return &RefusedTool{Name: names[i], err: err}
}

// ToolParts is the describer for logsafe: of a turn refused for one of its
// tools, "anthropic_tool:<name>". Only a *RefusedTool is read.
func ToolParts(err error) []string {
	var r *RefusedTool
	if !errors.As(err, &r) {
		return nil
	}
	return []string{"anthropic_tool:" + r.Name}
}

// invalidRequest says whether a 400 is the provider refusing the request as
// sent: the Claude API's invalid_request_error, or Bedrock's
// ValidationException, which carries no Claude error type.
func invalidRequest(api *sdk.Error) bool {
	if api.StatusCode != http.StatusBadRequest {
		return false
	}
	if t := string(api.Type()); t != "" {
		return t == "invalid_request_error"
	}
	if api.Response == nil {
		return false
	}
	name, _, _ := strings.Cut(api.Response.Header.Get("x-amzn-errortype"), ":")
	return name == "ValidationException"
}
