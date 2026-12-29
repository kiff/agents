// Package kiff is the tool adapter for KIFF's gateway (mcp.kiff.dev): an MCP
// client, over streamable HTTP, that lists the tools the agent's Cards reach
// and calls them with the agent's own KIFF key. The gateway checks every call
// against the Card before anything reaches the tool, and says in each result
// whether it held or refused the call.
//
// The key is sent only as the Authorization header. It is never logged, never
// put in an error, and never recorded in a session.
package kiff

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // a tool's image is decoded as what it says it is (DecodeConfig)
	_ "image/jpeg" // likewise
	_ "image/png"  // likewise
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kiff/agents/attach"
	"github.com/kiff/agents/logsafe"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// SessionArg is the argument a gateway tool declares to be told which chat a
// call comes from: kiff/agents sets it to the run's session on every call,
// over anything the model put there, and the model never sees it in the
// tool's schema. A tool opts in by declaring it, so no other tool gets an
// argument it doesn't know; on any other tool it's taken out, so the model
// never names a chat itself. KIFF forwards it like any argument, inside the
// call's permit (kiff/tafs#544: a Coach drive is its chat's alone).
const SessionArg = "agent_session"

// MaxImages, MaxImageBytes and MaxImageSide bound the images one gateway call
// returns (a drive's screenshot, kiff/tafs#544): what the model may read,
// never the record, which keeps the text alone. MaxImageSide is the model's
// own bound on a side once a request holds many images: past it, the whole
// request is refused, every later turn with it.
const (
	MaxImages     = 4
	MaxImageBytes = 1 << 20
	MaxImageSide  = 3000
)

// URL is KIFF's gateway.
const URL = "https://mcp.kiff.dev/mcp"

// protocolVersion is the MCP version this client speaks.
const protocolVersion = "2025-06-18"

// maxResponse bounds what one response may hold.
const maxResponse = 8 << 20

// Client talks to the gateway as one agent.
type Client struct {
	url  string
	key  string
	http *http.Client
	// planque and tenant, when set (WithPlanque), let a call paused in the
	// owner's Chrome wait for the person (pause.go): planque's address from
	// the runtime's own configuration, never from an answer.
	planque, tenant string

	mu sync.Mutex // held while initializing
	// ready is whether the session was opened: read without mu, so a warm
	// session's holder (Sessions) never waits on a handshake under way.
	ready atomic.Bool
	// trials is whether the gateway said it decides a call without sending
	// it (TrialCapability). A trial's call goes to a gateway that said so,
	// or nowhere: one that didn't would send it.
	trials bool
	// holds is whether the gateway said it holds a call for the owner when
	// asked (HoldCapability). A call that asks for a hold goes to a gateway
	// that said so, or nowhere: one that didn't would send it.
	holds bool
	// unwaited is whether the gateway said it opens no card for a call that
	// nobody waits for (NobodyWaitsCapability). To one that didn't, such a
	// call goes as any other.
	unwaited bool
	next     atomic.Int64

	smu     sync.Mutex
	session string // Mcp-Session-Id, once the gateway gives one

	// refused, when set (Sessions), is told of any answer the gateway
	// refused or failed, so a kept session isn't reused after it. It may be
	// called while mu is held (a failed handshake), so it must take no lock
	// that waits on a handshake: Sessions' only sets a flag.
	refused func()
}

// fail tells refused of a failed answer, and returns err.
func (c *Client) fail(err error) error {
	if c.refused != nil {
		c.refused()
	}
	return err
}

// New returns a client for the gateway at url, as the agent whose KIFF key is
// key. A nil hc uses http.DefaultClient. A client with no address could make
// no call, so New panics where url is empty: it's a mistake of its caller's,
// found as the client is made and not at its first call.
func New(url, key string, hc *http.Client) *Client {
	if url == "" {
		panic("kiff: a client needs the gateway's address")
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	return &Client{url: url, key: key, http: hc}
}

// Tools lists the tools the gateway offers this agent. A tool the gateway
// marks readOnlyHint is Read; every other is Write.
func (c *Client) Tools(ctx context.Context) ([]tool.Tool, error) {
	if err := c.init(ctx); err != nil {
		return nil, err
	}
	// Where a run's start goes: the handshake apart from the tool list (session.Mark).
	session.Mark(ctx, "handshake")
	var out []tool.Tool
	cursor := ""
	for {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page struct {
			Tools []struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"inputSchema"`
				// OutputSchema is what its results hold, when the vendor says.
				OutputSchema json.RawMessage `json:"outputSchema"`
				Annotations  *struct {
					ReadOnlyHint bool `json:"readOnlyHint"`
				} `json:"annotations"`
				// Meta is KIFF's _meta on the tool: its vendor name, from
				// KIFF's record of the connection (MetaVendorTool).
				Meta map[string]json.RawMessage `json:"_meta"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := c.read(ctx, "tools/list", params, true, &page); err != nil {
			return nil, err
		}
		for _, t := range page.Tools {
			schema := t.InputSchema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			access := tool.Write
			if t.Annotations != nil && t.Annotations.ReadOnlyHint {
				access = tool.Read
			}
			schema, session := withoutSessionArg(schema)
			var vendor, class string
			_ = json.Unmarshal(t.Meta[MetaVendorTool], &vendor) // a name that isn't a string is none
			_ = json.Unmarshal(t.Meta[MetaClass], &class)       // so is a class
			var noSignIn bool
			_ = json.Unmarshal(t.Meta[MetaNoSignIn], &noSignIn) // anything but true is false
			out = append(out, &gatewayTool{c: c, access: access, session: session, result: t.OutputSchema, vendor: vendor, class: class, does: doesListed(t.Meta[MetaDoes]), noSignIn: noSignIn,
				spec: model.ToolSpec{Name: t.Name, Description: t.Description, InputSchema: schema}})
		}
		if page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

// Call calls the account's tool name through the gateway, as this agent,
// whether or not the gateway lists it to the agent: KIFF decides it on the
// agent's Card all the same (Setup's reads, kiff/tafs#138).
func (c *Client) Call(ctx context.Context, name string, input json.RawMessage) (tool.Result, error) {
	if err := c.init(ctx); err != nil {
		return tool.Result{}, err
	}
	return (&gatewayTool{c: c, access: tool.Read, spec: model.ToolSpec{Name: name}}).Call(ctx, input)
}

type gatewayTool struct {
	c      *Client
	spec   model.ToolSpec
	access tool.Access
	// session: the tool declared SessionArg, so each call carries the run's
	// session in it.
	session bool
	// result is the tool's outputSchema, when the gateway lists one.
	result json.RawMessage
	// vendor is the tool's own name at its vendor, as the gateway lists it
	// from KIFF's record (MetaVendorTool); "" when it lists none.
	vendor string
	// class is the tool's class as the gateway lists it from KIFF's record
	// (MetaClass); "" when it lists none.
	class string
	// does is what the tool's calls do as the gateway lists it from KIFF's
	// record (MetaDoes); none when it lists nothing.
	does []tool.Fact
	// noSignIn: the gateway lists the tool as on a server that asks no sign-in (MetaNoSignIn).
	noSignIn bool
}

// MetaNoSignIn is the _meta key KIFF's gateway lists true under for a tool on a server that asks no sign-in, from KIFF's record of
// the connection (tool.NoSignInServer).
const MetaNoSignIn = "dev.kiff/no_sign_in"

// MetaClass is the _meta key KIFF's gateway lists a tool's class under:
// read, write, irreversible, delete or money, the class of its worst call,
// as KIFF classes it from its record of the approved connection tool, never
// the tool server's.
const MetaClass = "dev.kiff/class"

// MetaDoes is the _meta key KIFF's gateway lists what a tool's calls do
// under, each fact with the arguments that carry it (tool.Fact), from the same
// record as the class.
const MetaDoes = "dev.kiff/does"

// doesListed reads MetaDoes: none when the gateway lists nothing. One listed
// and not readable, or empty, is one fact this runtime doesn't know, so it's
// never taken for a tool that does nothing.
func doesListed(raw json.RawMessage) []tool.Fact {
	if len(raw) == 0 {
		return nil
	}
	var facts []tool.Fact
	if json.Unmarshal(raw, &facts) != nil || len(facts) == 0 {
		return []tool.Fact{{}}
	}
	return facts
}

// MetaVendorTool is the _meta key KIFF's gateway lists a tool's vendor name
// under: the tool's own name at its vendor, from KIFF's record of the approved
// connection tool, never the tool server's.
const MetaVendorTool = "dev.kiff/vendor_tool"

// withoutSessionArg is a tool's schema without SessionArg, and whether it
// declared it: the model never sees it, and kiff/agents sets it on each call.
// A schema that doesn't parse is kept as it came.
func withoutSessionArg(schema json.RawMessage) (json.RawMessage, bool) {
	// Most tools don't ask: their schema is kept as it came, never decoded, so
	// listing tools costs what it did (the bench gate on #342). A schema that
	// spells the key with escapes counts as not asking, which grants nothing.
	if !bytes.Contains(schema, []byte(SessionArg)) {
		return schema, false
	}
	var s map[string]any
	if json.Unmarshal(schema, &s) != nil {
		return schema, false
	}
	props, _ := s["properties"].(map[string]any)
	if _, ok := props[SessionArg]; !ok {
		return schema, false
	}
	delete(props, SessionArg)
	if req, ok := s["required"].([]any); ok {
		kept := req[:0]
		for _, r := range req {
			if r != SessionArg {
				kept = append(kept, r)
			}
		}
		s["required"] = kept
	}
	out, err := json.Marshal(s)
	if err != nil {
		return schema, false
	}
	return out, true
}

// withSession is a call's input with SessionArg set to session, or taken out
// when there is none (a call outside a run): never what the model put there.
func withSession(input json.RawMessage, session string) (json.RawMessage, error) {
	args := map[string]json.RawMessage{}
	if len(input) > 0 && string(input) != "null" {
		if err := json.Unmarshal(input, &args); err != nil {
			return nil, fmt.Errorf("its input is not a JSON object: %w", err)
		}
	}
	delete(args, SessionArg)
	if session != "" {
		v, err := json.Marshal(session)
		if err != nil {
			return nil, err
		}
		args[SessionArg] = v
	}
	return json.Marshal(args)
}

func (t *gatewayTool) Spec() model.ToolSpec { return t.spec }
func (t *gatewayTool) Access() tool.Access  { return t.access }
func (t *gatewayTool) Gateway() bool        { return true }

// ResultSchema is the tool's outputSchema, as the gateway listed it.
func (t *gatewayTool) ResultSchema() json.RawMessage { return t.result }

// VendorTool is the tool's name at its vendor, as KIFF's gateway lists it
// (MetaVendorTool); "" when it lists none (tool.VendorNamer).
func (t *gatewayTool) VendorTool() string { return t.vendor }

// NoSignIn says the gateway lists the tool as on a server that asks no sign-in (MetaNoSignIn).
func (t *gatewayTool) NoSignIn() bool { return t.noSignIn }

// KIFFClass is the tool's class as the gateway lists it (MetaClass).
func (t *gatewayTool) KIFFClass() string { return t.class }

// KIFFDoes is what the tool's calls do as the gateway lists it (MetaDoes).
func (t *gatewayTool) KIFFDoes() []tool.Fact { return t.does }

// Call calls the tool through the gateway and reads the gateway's state from
// the result's _meta.
func (t *gatewayTool) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	out, m, err := t.callMeta(ctx, input)
	// Its connection was busy with another call (nothing sent): wait the
	// time it said, then call once more, when the run's own deadline leaves
	// room for it. Still busy, or no room, the model gets that answer, which
	// never counts as a failure (tool.StateBusy).
	if err == nil && m.busy > 0 && m.busy <= MaxBusyWait && waitFits(ctx, time.Duration(m.busy)*BusyUnit) {
		select {
		case <-ctx.Done():
			return out, nil
		case <-time.After(time.Duration(m.busy) * BusyUnit):
		}
		// Nothing was sent, and the first operation's answer is the
		// refusal, so it goes as an operation of its own, as a step sent
		// again after the owner's Resume does (pause.go).
		out, m, err = t.callMeta(tool.WithCall(ctx, tool.CallFrom(ctx)+"\x00busy"), withoutOperation(input))
	}
	if err == nil {
		out = t.waitPaused(ctx, input, out, m.paused)
	}
	if err == nil {
		t.checkStep(ctx, input, out)
	}
	return out, err
}

// checkStep names this call as the check of a step the owner answered "done" in this run (your_step), when it is
// the run's first read about the same case since: a read (a tool KIFF marks read-only, or a read of a tool that
// both reads and writes), sent and not failed, never a write, held or refused call. Each step takes one check;
// one KIFF refuses, or a failure to post it, leaves the step to settle "not checked" after KIFF's hour, as without.
func (t *gatewayTool) checkStep(ctx context.Context, input json.RawMessage, out tool.Result) {
	checks := run.ChecksFrom(ctx)
	if checks == nil || out.IsError || out.State == tool.StateHeld || out.State == tool.StateRefused || out.State == tool.StateWaiting ||
		out.Trial != nil || !tool.Reads(t, input) {
		return
	}
	ref, ok := run.RefFrom(ctx)
	id := tool.CallFrom(ctx)
	if !ok || ref.Run == "" || id == "" {
		return
	}
	w, ok := checks.Take(aboutOf(input))
	if !ok {
		return
	}
	if err := w.Post(ctx, run.OperationOf(ref.Run, id, input)); err != nil {
		slog.WarnContext(ctx, "your_step check not kept", "handoff", w.Handoff, logsafe.Attr(err))
	}
}

// callMeta is Call, with what the gateway said in MetaKey.
func (t *gatewayTool) callMeta(ctx context.Context, input json.RawMessage) (tool.Result, meta, error) {
	if len(input) == 0 {
		input = json.RawMessage(`{}`)
	}
	// The chat the call comes from, for a tool that asked for it: the run's own
	// session, never the model's word for it. On every other tool it's taken out,
	// so a model never names a chat to a tool whose stored schema predates the
	// argument (#342). Set before the operation ID, so a model's value
	// never makes two operations of one action.
	{
		// Decoded, never matched as bytes: a key written with JSON escapes
		// ("agent\u005fsession") is the same key (#342).
		session := ""
		if ref, ok := run.RefFrom(ctx); ok && t.session {
			session = ref.Session
		}
		with, err := withSession(input, session)
		if err != nil {
			return tool.Result{}, meta{}, fmt.Errorf("kiff: %s: %w", t.spec.Name, err)
		}
		input = with
	}
	// A run's call goes with its own operation ID, the same each time the
	// call is made: after a crash, KIFF gives its first outcome back rather
	// than act twice. One the model named is kept as the name of the action
	// within the run (run.OperationOf), so its repeat of an action is still
	// the same operation. A trial's call is only decided, never sent, so it
	// needs none; a call made outside a run's loop (Collect) brings its own.
	if ref, ok := run.RefFrom(ctx); ok && ref.Run != "" {
		if id := tool.CallFrom(ctx); id != "" {
			if _, trial := run.TrialFrom(ctx); !trial {
				with, err := withOperation(input, run.OperationOf(ref.Run, id, input))
				if err != nil {
					return tool.Result{}, meta{}, fmt.Errorf("kiff: call %s: %w", id, err)
				}
				input = with
			}
		}
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			// An image's (MCP's image content): base64 data and its type.
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
			// A file's (MCP's embedded resource): its name in uri, and base64 bytes.
			Resource struct {
				URI      string `json:"uri"`
				MimeType string `json:"mimeType"`
				Text     string `json:"text"`
				Blob     string `json:"blob"`
			} `json:"resource"`
		} `json:"content"`
		IsError bool `json:"isError"`
		// Meta is kept opaque: the gateway passes other namespaces through
		// from the tool, and only MetaKey is KIFF's to read.
		Meta map[string]json.RawMessage `json:"_meta"`
		// Structured is read only for a run paused in the owner's Chrome (pause.go).
		Structured json.RawMessage `json:"structuredContent"`
	}
	params := map[string]any{"name": t.spec.Name, "arguments": input}
	if marks := tool.ProvenanceFrom(ctx); len(marks) > 0 {
		// Where each value a browser act types, or a browser open's address carries in its query or path, came from, as
		// the runtime marked it: in the call's _meta, beside the arguments, so neither the model nor the site
		// writes or reads it.
		params["_meta"] = map[string]any{MetaProvenance: marks}
	}
	if err := t.c.call(ctx, "tools/call", params, &res); err != nil {
		return tool.Result{}, meta{}, err
	}
	var text []string
	var images []model.Image
	var files []tool.File
	for _, c := range res.Content {
		switch c.Type {
		case "resource":
			// A file the call gave (a receipt, an invoice's PDF): the run keeps and reads it, or says why it can't.
			if c.Resource.Blob == "" {
				text = append(text, c.Resource.Text)
				continue
			}
			name := fileName(c.Resource.URI)
			switch b, err := base64.StdEncoding.DecodeString(c.Resource.Blob); {
			case err != nil || len(b) == 0:
				text = append(text, fmt.Sprintf("[%s: a file this call gave, which can't be read: it came damaged]", name))
			case len(files) >= attach.MaxPerMessage:
				text = append(text, fmt.Sprintf("[%s: a file this call gave, not opened: a call gives at most %d]", name, attach.MaxPerMessage))
			default:
				files = append(files, tool.File{Name: name, MediaType: c.Resource.MimeType, Bytes: b})
			}
		case "text":
			text = append(text, c.Text)
		case "image":
			// A tool's picture (a screenshot of the app Coach drives, kiff/tafs#544): kept for
			// the model only when it's an image type it reads, within MaxImageBytes, and at
			// most MaxImages a call; anything else is a line saying so, never dropped silently.
			b, err := base64.StdEncoding.DecodeString(c.Data)
			var cfg image.Config
			format := ""
			if err == nil && len(b) > 0 && len(b) <= MaxImageBytes {
				// Decoded as what it says it is before it's kept: an image the model can't read
				// would fail this turn and every later one that carries it (#339). The
				// header first, which bounds its size, then the whole of it, so one cut short is
				// caught too.
				cfg, format, err = image.DecodeConfig(bytes.NewReader(b))
				if err == nil && cfg.Width <= MaxImageSide && cfg.Height <= MaxImageSide {
					_, _, err = image.Decode(bytes.NewReader(b))
				}
			}
			switch {
			case len(b) > MaxImageBytes:
				text = append(text, fmt.Sprintf("[an image of %d bytes, over the %d a tool's image may be]", len(b), MaxImageBytes))
			case err != nil || len(b) == 0 || !slices.Contains(model.ImageTypes, c.MimeType) || "image/"+format != c.MimeType:
				text = append(text, "[an image the tool sent that couldn't be read]")
			case cfg.Width > MaxImageSide || cfg.Height > MaxImageSide:
				text = append(text, fmt.Sprintf("[an image of %d×%d pixels, over the %d a side a tool's image may be]", cfg.Width, cfg.Height, MaxImageSide))
			case len(images) >= MaxImages:
				text = append(text, fmt.Sprintf("[more than %d images: the rest left out]", MaxImages))
			default:
				images = append(images, model.Image{MediaType: c.MimeType, Bytes: b})
			}
		}
	}
	var m meta
	if raw, ok := res.Meta[MetaKey]; ok {
		if err := json.Unmarshal(raw, &m); err != nil {
			return tool.Result{}, meta{}, fmt.Errorf("kiff: the gateway's %s: %w", MetaKey, err)
		}
	}
	if res.IsError {
		m.paused = pausedOf(res.Structured)
		// Only where KIFF names the connection's refusal: a vendor writes its own answer as it likes.
		if str(m.ConnectionRefusal) == codeBrowserBusy {
			m.busy = busyOf(res.Structured)
		}
	}
	if len(images) > 0 {
		// The record keeps the text alone: said, so a run resumed from it knows an image was
		// there and is no longer in view (#339).
		text = append(text, fmt.Sprintf("[%d image(s) with this answer, for this run only: not kept once it pauses]", len(images)))
	}
	out := tool.Result{Text: strings.Join(text, "\n"), IsError: res.IsError, State: m.State, Invocation: str(m.Invocation), Images: images, Files: files}
	// Whose session a browser call read its page with, as planque marks its answer (MetaRead): from the answer's
	// _meta only, never its content, which a site writes. A mark that names neither session is none at all.
	out.ReadSession = readSession(res.Meta[MetaRead])
	// The connection's own code for refusing the call, as the gateway names it (never the tool's own answer): what
	// reads the call goes by the code, never by the refusal's words.
	if code := str(m.ConnectionRefusal); res.IsError && tool.IsCode(code) {
		out.Code = code
	}
	if res.IsError && out.Code == "" {
		out.AppSaid, out.NoAnswer = appSaid(res.Structured)
	}
	// What the call is on: the argument KIFF's Card scopes on, where KIFF
	// says it is in the call's arguments (never a guess), and only a string.
	if name := str(m.ResourceArgument); name != "" {
		path := str(m.ResourcePath)
		if path == "" {
			path = name
		}
		out.Resource = str(atPath(input, path))
	}
	if m.busy > 0 {
		out.State = tool.StateBusy
	}
	if m.State == tool.StateRefused && run.NobodyWaitsFrom(ctx) {
		var codes []string
		if json.Unmarshal(m.Reasons, &codes) == nil && len(codes) == 1 {
			out.NotMade = codes[0]
		}
	}
	if _, trial := run.TrialFrom(ctx); trial {
		// A trial never pauses: KIFF answers its writes with a decision. It
		// sends nothing, so there's nothing for the Record to name.
		out.Trial, out.State, out.Resource = m.Trial, "", ""
		return out, m, nil
	}
	// A sent call whose outcome comes later: KIFF's gateway says so in the
	// call's _meta (dev.kiff/call.wait), with the event and the key the run
	// waits for, and only for a planque connection's tool naming its own
	// grant. The tool's own content never says it: the gateway strips
	// pending and wait_for from every forwarded answer, and a tool can't
	// write dev.kiff/ itself. Only a call that went (not held, not refused,
	// not an error) waits.
	if w := m.Wait; w != nil && !res.IsError && m.State != tool.StateHeld && m.State != tool.StateRefused && w.Event != "" && w.Key != "" {
		out.State = tool.StateWaiting
		wait := *w
		out.Wait = &wait
	}
	// A hand-over's answer the person hasn't given yet (planque's browse_hand_result, "waiting"): the run pauses on
	// it, as on a held call, until planque's signed answer comes (server/planquehand) or HandWait ends. Only a call
	// that went and answered; never a held, refused or failed one.
	if t.vendor == HandResultTool && !res.IsError && (m.State == "" || m.State == tool.StateForwarded) {
		if hand := waitingHand(res.Structured); hand != "" {
			out.State = tool.StateHeld
			out.Hold = &tool.Hold{Operation: str(atPath(input, OperationArg)), Exception: run.HandException(hand), Expires: time.Now().UTC().Add(HandWait)}
			return out, m, nil
		}
	}
	if m.State == tool.StateHeld {
		// Only state says whether the call is held. The hold's fields are
		// read best effort: one KIFF writes in another shape is left empty,
		// and an empty expiry fails closed, so the run still pauses.
		// A call made without kiff_operation_id is keyed by KIFF's own
		// "tc-…" key, which the gateway takes as kiff_operation_id too.
		op := str(m.OperationID)
		if op == "" {
			op = str(m.Invocation)
		}
		out.Hold = &tool.Hold{Operation: op, Exception: str(m.ExceptionID)}
		var at string
		if json.Unmarshal(m.HoldExpiresAt, &at) == nil {
			if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
				out.Hold.Expires = t.UTC()
			}
		}
	}
	return out, m, nil
}

// atPath is the value at a dotted path in a call's arguments
// ("parameters.charge"), as KIFF's gateway reads it (lookupPath): each segment
// a key of an object. Nil when the path isn't there.
func atPath(input json.RawMessage, path string) json.RawMessage {
	cur := input
	for _, seg := range strings.Split(path, ".") {
		if seg == "" {
			return nil
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(cur, &obj) != nil {
			return nil
		}
		next, ok := obj[seg]
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

// str is raw as a JSON string, or "" when it isn't one.
func str(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// MetaProvenance is the call's _meta key for where each value a browser act types came from, by the ref of the
// field it fills, or each value a browser open's address carries in its query, by "query:" and the parameter's
// name, after a "#", by "fragment:", and in its path, by "path:" and the segment's index: "request", "records" or "unknown" (tool.WithProvenance). KIFF reads a fill as staying on the site only
// under an exact "request"; a call without it is unknown.
const MetaProvenance = "dev.kiff/provenance"

// MetaKey is the result _meta key where the gateway says what happened to a
// call it wrote the result of.
const MetaKey = "dev.kiff/call"

// MetaRead is the result _meta key where planque says whose session a browser call read its page with:
// {"session": "person"} or {"session": "none"}, absent on a result that read no page (tool.Result.ReadSession).
const MetaRead = "dev.kiff/read"

// readSession is the session raw (MetaRead) names: tool.ReadPerson or tool.ReadNone, "" for anything else.
func readSession(raw json.RawMessage) string {
	var read struct {
		Session string `json:"session"`
	}
	if json.Unmarshal(raw, &read) != nil || (read.Session != tool.ReadPerson && read.Session != tool.ReadNone) {
		return ""
	}
	return read.Session
}

// meta is what this client reads at MetaKey.
type meta struct {
	State string `json:"state"`
	// Reasons are KIFF's codes for a call it refused, read only on a call
	// that nobody waits for.
	Reasons json.RawMessage `json:"reasons"`
	// busy is the seconds a connection busy with another call (planque's
	// browser_busy, nothing sent) said to wait: 0 for any other answer.
	busy int
	// Retry "same_call" means the call has no final outcome yet: repeating
	// it gets the answer.
	Retry      string          `json:"retry"`
	Invocation json.RawMessage `json:"invocation"`
	// ResourceArgument names the argument the call's Card scopes on (the
	// gateway tool's resource argument): its name, never its value.
	ResourceArgument json.RawMessage `json:"resource_argument"`
	// ResourcePath is where that argument's value is in the call's
	// arguments, dotted ("parameters.charge"): the name itself when it's at
	// the top level (a sealed connection's resource_path).
	ResourcePath  json.RawMessage `json:"resource_path"`
	OperationID   json.RawMessage `json:"operation_id"`
	ExceptionID   json.RawMessage `json:"exception_id"`
	HoldExpiresAt json.RawMessage `json:"hold_expires_at"`
	// Trial is KIFF's decision on a trial's write, which it never sent
	// (kiff/tafs#107): only for a call made with KIFF-Trial.
	Trial *tool.TrialDecision `json:"trial"`
	// Wait is what a sent call waits for when its outcome comes later as
	// the vendor's event (the slow-tools design): written by the gateway
	// only, for a planque connection's tool on the caller's own grant.
	Wait *tool.Wait `json:"wait"`
	// ConnectionRefusal is the connection's own code for a call it refused
	// before sending anything: written by the gateway only, for a planque
	// connection's tool on the caller's own account. A tool's structured
	// content is never read for it: a vendor writes that as it likes.
	ConnectionRefusal json.RawMessage `json:"connection_refusal"`
	// paused is the run the answer says is paused in the owner's Chrome
	// (pause.go), read from its structured content; never in _meta.
	paused pausedRun
}

// TrialHeader asks KIFF to decide a call and not send it (kiff/tafs#107):
// its value is the draft whose Cards decide, or "live". Set from the run's
// trial mark only, never from anything the model wrote.
const TrialHeader = "KIFF-Trial"

// TrialRunHeader names the trial's run, from the same mark: KIFF counts
// the trial's earlier allowed writes toward the Cards' limits, and
// refuses a trial's write that names none.
const TrialRunHeader = "KIFF-Trial-Run"

// RunGrantHeader carries the run's grant on each of its calls: the person
// KIFF signed it for asked, so KIFF records the call, and any hold it
// opens, as theirs. Set from the stored run only, never from the model.
const RunGrantHeader = "KIFF-Run-Grant"

// RunHeader names the run a call is made in, so KIFF can sign it into the
// call's permit (claim `run`) and a vendor can tell which run made the call:
// planque puts it on each step it sends the owner's Chrome, which works in
// the person's own tab only for the run they started there. Set from the
// stored run only (run.RefFrom), never from anything the model wrote.
const RunHeader = "KIFF-Run"

// init opens the MCP session once.
func (c *Client) init(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ready.Load() {
		return nil
	}
	params := map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "kiff-agents", "version": "0"},
	}
	var res struct {
		Capabilities struct {
			Experimental map[string]json.RawMessage `json:"experimental"`
		} `json:"capabilities"`
	}
	if err := c.read(ctx, "initialize", params, true, &res); err != nil {
		return err
	}
	var trials bool
	c.trials = json.Unmarshal(res.Capabilities.Experimental[TrialCapability], &trials) == nil && trials
	var holds bool
	c.holds = json.Unmarshal(res.Capabilities.Experimental[HoldCapability], &holds) == nil && holds
	var unwaited bool
	c.unwaited = json.Unmarshal(res.Capabilities.Experimental[NobodyWaitsCapability], &unwaited) == nil && unwaited
	if err := c.read(ctx, "notifications/initialized", nil, false, nil); err != nil {
		return err
	}
	c.ready.Store(true)
	return nil
}

func (c *Client) call(ctx context.Context, method string, params any, out any) error {
	if err := c.init(ctx); err != nil {
		return err
	}
	if _, trial := run.TrialFrom(ctx); trial && method == "tools/call" && !c.trials {
		return ErrNoTrials
	}
	if run.HoldFrom(ctx) && method == "tools/call" && !c.holds {
		return ErrNoHolds
	}
	return c.post(ctx, method, params, true, out)
}

// ReadRetryWait is how long a read waits before its one retry after the
// gateway answered 502.
var ReadRetryWait = time.Second

// read posts a message that only reads (opening the session, listing tools)
// and, when the gateway answers 502 (a deploy, a cold start), tries once
// more. An action (tools/call) is never retried here: the gateway may have
// sent it already.
func (c *Client) read(ctx context.Context, method string, params any, withID bool, out any) error {
	err := c.post(ctx, method, params, withID, out)
	var h *HTTPError
	if !errors.As(err, &h) || h.Status != http.StatusBadGateway {
		return err
	}
	select {
	case <-ctx.Done():
		return err
	case <-time.After(ReadRetryWait):
	}
	return c.post(ctx, method, params, withID, out)
}

// HTTPError is a gateway answer that wasn't 2xx.
type HTTPError struct {
	Method string
	Status int
	Body   string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("kiff: %s: HTTP %d: %s", e.Method, e.Status, e.Body)
}

// Is makes a 401 to initialize tool.ErrKeyRefused: the gateway took no step
// yet, and refused the agent's key itself ("a valid agent key is required").
func (e *HTTPError) Is(target error) bool {
	return target == tool.ErrKeyRefused && e.Method == "initialize" && e.Status == http.StatusUnauthorized
}

// TrialCapability is the experimental capability a gateway that decides
// trials (KIFF-Trial) declares in its initialize answer, as true.
const TrialCapability = "dev.kiff/trial"

// ErrNoTrials is a trial's call to a gateway that hasn't said it decides
// trials: it was not sent, since that gateway would send it for real.
var ErrNoTrials = errors.New("kiff: this gateway doesn't run trials yet; the call was not sent")

// HoldCapability is the experimental capability a gateway that holds a call
// for the owner when asked (HoldHeader) declares in its initialize answer,
// as true.
const HoldCapability = "dev.kiff/hold"

// ErrNoHolds is a call that asks for a hold, to a gateway that hasn't said
// it holds one when asked: it was not sent, since that gateway would send it.
var ErrNoHolds = fmt.Errorf("kiff: this gateway doesn't hold a call for the owner when asked yet: %w", tool.ErrNotSent)

// HoldHeader asks KIFF to hold a call for the owner, whatever the Card
// allows: KIFF still refuses one the Card refuses. Its value is HoldOwner.
// Set from the run's hold mark only (run.HoldFrom), never from anything the
// model wrote.
const HoldHeader = "KIFF-Hold"

// HoldOwner is HoldHeader's value: the owner answers, as KIFF's managers for
// the agent; who answers is never the header's to say.
const HoldOwner = "owner"

// NobodyWaitsCapability is the experimental capability a gateway that honours
// NobodyWaitsHeader declares in its initialize answer, as true.
const NobodyWaitsCapability = "dev.kiff/nobody-waits"

// NobodyWaitsHeader tells KIFF that nobody waits for a call's answer: KIFF
// makes it only where the Cards let it go with nobody asked and none of their
// owner's count used, else it answers a code and opens no card
// (tool.Result.NotMade). Set from the runtime's mark only
// (run.NobodyWaitsFrom), never from anything the model wrote.
const NobodyWaitsHeader = "KIFF-Nobody-Waits"

// Error is a JSON-RPC error the gateway answered with.
type Error struct {
	Method  string
	Code    int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("kiff: %s: %s (%d)", e.Method, e.Message, e.Code) }

// invalidParams is JSON-RPC's code for a request whose parameters don't fit.
const invalidParams = -32602

// Is says a tools/call the gateway refused for its arguments was not sent
// (tool.ErrNotSent): it reads them before it decides or forwards anything, and
// an app's own error is a call's result, never this one.
func (e *Error) Is(target error) bool {
	return target == tool.ErrNotSent && e.Method == "tools/call" && e.Code == invalidParams
}

// post sends one JSON-RPC message. A request (withID) waits for its response,
// as JSON or as a server-sent event stream; a notification wants a 2xx only.
func (c *Client) post(ctx context.Context, method string, params any, withID bool, out any) error {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	var id int64
	if withID {
		id = c.next.Add(1)
		msg["id"] = id
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("MCP-Protocol-Version", protocolVersion)
	if t, ok := run.TrialFrom(ctx); ok {
		draft := t.Draft
		if draft == "" {
			draft = "live"
		}
		req.Header.Set(TrialHeader, draft)
		if t.Run != "" {
			req.Header.Set(TrialRunHeader, t.Run)
		}
	}
	if g := run.GrantFrom(ctx); g != "" {
		req.Header.Set(RunGrantHeader, g)
	}
	if run.HoldFrom(ctx) {
		req.Header.Set(HoldHeader, HoldOwner)
	}
	if method == "tools/call" && c.unwaited && run.NobodyWaitsFrom(ctx) {
		req.Header.Set(NobodyWaitsHeader, "1")
	}
	if ref, ok := run.RefFrom(ctx); ok && ref.Run != "" {
		req.Header.Set(RunHeader, ref.Run)
	}
	c.smu.Lock()
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	c.smu.Unlock()
	resp, err := c.http.Do(req)
	if err != nil {
		return c.fail(fmt.Errorf("kiff: %s: %w", method, scrub(err, c.key)))
	}
	defer resp.Body.Close()
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		c.smu.Lock()
		c.session = sid
		c.smu.Unlock()
	}
	if resp.StatusCode/100 != 2 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return c.fail(&HTTPError{Method: method, Status: resp.StatusCode, Body: c.redact(strings.TrimSpace(string(snippet)))})
	}
	if !withID {
		return nil
	}
	raw, err := readResponse(resp, id)
	if err != nil {
		return c.fail(fmt.Errorf("kiff: %s: %w", method, scrub(err, c.key)))
	}
	var rpc struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpc); err != nil {
		return fmt.Errorf("kiff: %s: %w", method, err)
	}
	if rpc.Error != nil {
		return c.fail(&Error{Method: method, Code: rpc.Error.Code, Message: c.redact(rpc.Error.Message)})
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(rpc.Result, out)
}

// readResponse returns the JSON-RPC response with id, from a JSON body or an
// event stream.
func readResponse(resp *http.Response, id int64) (json.RawMessage, error) {
	r := io.LimitReader(resp.Body, maxResponse)
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return io.ReadAll(r)
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxResponse)
	var data strings.Builder
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "data:"):
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		case line == "" && data.Len() > 0:
			msg := json.RawMessage(data.String())
			data.Reset()
			var head struct {
				ID *int64 `json:"id"`
			}
			if json.Unmarshal(msg, &head) == nil && head.ID != nil && *head.ID == id {
				return msg, nil
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("the event stream ended without a response")
}

// redact keeps the key out of text the gateway sent back, which reaches
// errors, tool results and the model.
func (c *Client) redact(s string) string {
	if c.key == "" {
		return s
	}
	return strings.ReplaceAll(s, c.key, "[key]")
}

// AnswerError is KIFF answering a call with a status it doesn't succeed
// with. Words are KIFF's body, the key scrubbed out. A log line reads only
// its status (HTTPStatusCode, through logsafe), never its words.
type AnswerError struct {
	Op     string
	Status int
	Words  string
}

func (e *AnswerError) Error() string {
	return fmt.Sprintf("kiff: %s: %d %s: %s", e.Op, e.Status, http.StatusText(e.Status), e.Words)
}

// Is makes a 401 or a 403 to a run's start tool.ErrKeyRefused: KIFF said no,
// where any other status is a fault or a wait, and no answer.
func (e *AnswerError) Is(target error) bool {
	return target == tool.ErrKeyRefused && e.Op == "allowance" && (e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden)
}

// HTTPStatusCode is KIFF's status.
func (e *AnswerError) HTTPStatusCode() int { return e.Status }

// scrub keeps the key out of an error's text.
func scrub(err error, key string) error {
	if key == "" || !strings.Contains(err.Error(), key) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), key, "[key]"))
}

// MaxBusyWait is the longest wait, in seconds, the gateway tool takes for a
// busy connection before calling once more: a longer one goes back to the
// model as said. planque's browser can say up to 150 s: a fresh task's start
// (90 s) plus its worker's longest spacing per host (60 s). A shorter bound
// hands the model a wait it retries at once, inside the window, until its run
// ends; waitFits keeps any wait inside the run's own deadline.
const MaxBusyWait = 180

// waitFits is whether a wait of d ends before ctx's deadline, with a call's
// time left after it; a context with no deadline always has room.
func waitFits(ctx context.Context, d time.Duration) bool {
	end, ok := ctx.Deadline()
	return !ok || time.Until(end) > d+busyCallRoom
}

// busyCallRoom is the time a call needs after a wait for its answer to count.
var busyCallRoom = 5 * time.Second

// codeBrowserBusy is planque's code for a call its browser was too busy with another to take.
const codeBrowserBusy = "browser_busy"

// busyOf is the seconds to wait that a connection's refusal says when it was
// busy with another call and sent nothing (planque's browser_busy, sent:
// false, retry_after), or 0.
func busyOf(structured json.RawMessage) int {
	var sc struct {
		RefusedBy  string `json:"refused_by"`
		Code       string `json:"code"`
		Sent       *bool  `json:"sent"`
		RetryAfter int    `json:"retry_after"`
	}
	if json.Unmarshal(structured, &sc) != nil || sc.RefusedBy != "connection" || sc.Code != codeBrowserBusy || sc.Sent == nil || *sc.Sent || sc.RetryAfter < 1 {
		return 0
	}
	return sc.RetryAfter
}

// appSaid is what an error's structured content says of how the app answered (Result.AppSaid), or why its connection has
// no answer of the app's to pass on (Result.NoAnswer). planque writes both, in one form for every way it reaches an app. A
// server of the person's own may write them of itself, so they're told, and decide nothing.
func appSaid(structured json.RawMessage) (said, noAnswer string) {
	var sc struct {
		RefusedBy string `json:"refused_by"`
		Status    int    `json:"status"`
		Code      string `json:"code"`
	}
	if json.Unmarshal(structured, &sc) != nil {
		return "", ""
	}
	switch sc.RefusedBy {
	case "connection":
		if tool.IsCode(sc.Code) {
			return "", sc.Code
		}
	case "app":
		var parts []string
		if sc.Status >= 100 && sc.Status <= 599 {
			parts = append(parts, strconv.Itoa(sc.Status))
		}
		if appCode.MatchString(sc.Code) {
			parts = append(parts, sc.Code)
		}
		return strings.Join(parts, " "), ""
	}
	return "", ""
}

// appCode is the shape of an app's own error code ("FAILED_PRECONDITION", "ErrorAccessDenied", "resource_missing"): one
// word, never a sentence, which could quote what the call was about.
var appCode = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{1,63}$`)

// BusyUnit is what a connection's retry_after counts in: a second (a
// variable for tests).
var BusyUnit = time.Second

// fileName is the name a file's uri ends in, or "file".
func fileName(uri string) string {
	if _, rest, ok := strings.Cut(uri, ":"); ok {
		uri = rest
	}
	uri = uri[strings.LastIndex(uri, "/")+1:]
	if n, err := url.PathUnescape(uri); err == nil {
		uri = n
	}
	return attach.GivenName(uri)
}
