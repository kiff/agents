package testaccount

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// A connector agent is a fresh agent on a managed connector's app, as the
// owner connects one: Setup asks for the app, the phone approves and signs in
// at the vendor, Setup sets the taf's tools with their profile, the phone
// reads KIFF's words for that profile and approves both digests, and the
// phone subscribes the taf to the app's events. Then the Cards and the key,
// as NewAgent.

// ConnectorSpec is what a fresh connector agent is made of.
type ConnectorSpec struct {
	ID, Label string
	// Provider and Toolkit name the app in planque's catalog
	// (connector:<provider>:<toolkit>).
	Provider, Toolkit string
	// Tools are the provider's tools the taf calls, by their slug, with the
	// names it calls them by.
	Tools []ConnectorTool
	// Profile is the connection's kiff.profile.v1, as Setup sends it.
	Profile json.RawMessage
	// Events are the app's events the taf listens to, each subscribed on the
	// phone's signature.
	Events []ConnectorEvent
	Cards  []map[string]any
}

// ConnectorTool is one of the app's tools: its slug, and the taf's name and
// title for it.
type ConnectorTool struct {
	Slug, Name, Title string
}

// ConnectorEvent is one of the app's events, by its slug, with its
// subscription's config (an empty object when it takes none).
type ConnectorEvent struct {
	Slug   string
	Config json.RawMessage
}

// NewConnectorAgent makes a fresh agent on a managed connector's app. A step
// that fails undoes what came before it, as NewAgent does.
func (a Account) NewConnectorAgent(ctx context.Context, spec ConnectorSpec, made func(agent string) error) (ag Agent, err error) {
	if spec.ID == "" || spec.Provider == "" || spec.Toolkit == "" || len(spec.Tools) == 0 {
		return ag, errors.New("a connector agent needs its id, its app and its tools")
	}
	ag.ID = spec.ID
	defer func() {
		if err != nil {
			err = errors.Join(err, a.Remove(context.WithoutCancel(ctx), ag))
			ag = Agent{}
		}
	}()

	entry := "connector:" + spec.Provider + ":" + spec.Toolkit
	ask := map[string]any{"agent": ag.ID, "agent_name": spec.Label, "new_sign_in": true}
	r, err := a.Setup.Do(ctx, http.MethodPost, a.Phone.AccountPath()+"/catalog/"+url.PathEscape(entry)+"/grants", ask)
	if err != nil {
		return ag, fmt.Errorf("asking for the app: %w", err)
	}
	if err := r.Err(); err != nil {
		return ag, fmt.Errorf("asking for the app: %w", err)
	}
	g, _ := r.Body["grant"].(map[string]any)
	ag.Grant, _ = g["id"].(string)
	digest, _ := g["digest"].(string)
	if ag.Grant == "" || digest == "" {
		return ag, errors.New("planque's answer to the app's ask names no grant or digest")
	}
	if status, err := a.Phone.ApproveAndSignIn(ctx, Grant{ID: ag.Grant, Digest: digest}); err != nil {
		return ag, fmt.Errorf("the sign-in: %w", err)
	} else if !strings.Contains(status, "listed") {
		return ag, fmt.Errorf("after the sign-in the grant isn't listed: %s", status)
	}

	// planque selects only tools it served this grant in its catalog (its
	// definitions are kept as it lists them), so the whole catalog is read
	// first, and every tool the spec asks for must be on it.
	if err := a.readCatalog(ctx, ag.Grant, spec.Tools); err != nil {
		return ag, err
	}
	tools := make([]map[string]string, len(spec.Tools))
	for i, t := range spec.Tools {
		tools[i] = map[string]string{"tool": t.Slug, "name": t.Name, "title": t.Title}
	}
	r, err = a.Setup.Do(ctx, http.MethodPost, a.Phone.AccountPath()+"/grants/"+url.PathEscape(ag.Grant)+"/tools", map[string]any{"tools": tools, "profile": spec.Profile})
	if err != nil {
		return ag, fmt.Errorf("setting the tools: %w", err)
	}
	if err := r.Err(); err != nil {
		return ag, fmt.Errorf("setting the tools: %w", err)
	}
	seen, err := a.Phone.Grant(ctx, ag.Grant)
	if err != nil {
		return ag, err
	}
	approve := map[string]any{"digest": seen.Digest}
	if len(seen.Request.Profile) > 0 && string(seen.Request.Profile) != "null" {
		words, err := a.ProfileWords(ctx, seen.Request.Profile)
		if err != nil {
			return ag, err
		}
		approve["kiff_profile"] = words
	}
	r, err = a.Phone.Planque.Do(ctx, http.MethodPost, a.Phone.AccountPath()+"/grants/"+url.PathEscape(ag.Grant)+"/approve", approve)
	if err != nil {
		return ag, fmt.Errorf("approving the tools: %w", err)
	}
	if err := r.Err(); err != nil {
		return ag, fmt.Errorf("approving the tools: %w", err)
	}
	if st, _ := r.Body["status"].(string); st != "connected" {
		return ag, fmt.Errorf("after approving its tools the grant is %q", st)
	}

	if len(spec.Events) > 0 {
		seen, err = a.Phone.Grant(ctx, ag.Grant)
		if err != nil {
			return ag, err
		}
		if seen.Account == "" {
			return ag, errors.New("the connected grant names no account to subscribe on")
		}
		for _, e := range spec.Events {
			config := e.Config
			if len(config) == 0 {
				config = json.RawMessage(`{}`)
			}
			r, err := a.Phone.Planque.Do(ctx, http.MethodPost, a.Phone.AccountPath()+"/grants/"+url.PathEscape(ag.Grant)+"/triggers",
				map[string]any{"account": seen.Account, "slug": e.Slug, "config": config})
			if err != nil {
				return ag, fmt.Errorf("subscribing to %s: %w", e.Slug, err)
			}
			if err := r.Err(); err != nil {
				return ag, fmt.Errorf("subscribing to %s: %w", e.Slug, err)
			}
		}
	}

	ag.Key, err = a.draftAndClaim(ctx, ag.ID, spec.Label, spec.Cards, made)
	return ag, err
}

// ProfileDigests is what the phone signs beside a grant's digest when it
// approves a profile: the profile's and KIFF's words' digests.
type ProfileDigests struct {
	ProfileSHA256 string `json:"profile_sha256"`
	WordsSHA256   string `json:"words_sha256"`
}

// ProfileWords asks KIFF for its words for profile, in English, and checks
// them as the phone does before anything is shown (kiff/tafs
// ProfileWords.checked): kiff.words.v1 or v2, the profile's digest the one of
// the profile sent, and the words' digest the one of the words.
func (a Account) ProfileWords(ctx context.Context, profile json.RawMessage) (ProfileDigests, error) {
	r, err := a.KIFF.Do(ctx, http.MethodPost, "/v1/profiles/words?v=2", profile)
	if err != nil {
		return ProfileDigests{}, fmt.Errorf("KIFF's words: %w", err)
	}
	if err := r.Err(); err != nil {
		return ProfileDigests{}, fmt.Errorf("KIFF's words: %w", err)
	}
	return checkedWords(profile, []byte(r.Raw))
}

func checkedWords(profile json.RawMessage, raw []byte) (ProfileDigests, error) {
	var answer struct {
		Words         json.RawMessage `json:"words"`
		ProfileSHA256 string          `json:"profile_sha256"`
		WordsSHA256   string          `json:"words_sha256"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil || len(answer.Words) == 0 {
		return ProfileDigests{}, errors.New("KIFF's words: no words")
	}
	var v struct {
		V string `json:"v"`
	}
	if json.Unmarshal(answer.Words, &v) != nil || (v.V != "kiff.words.v1" && v.V != "kiff.words.v2") {
		return ProfileDigests{}, errors.New("KIFF's words: not kiff.words.v1 or v2")
	}
	p, err := CanonicalSHA256(profile)
	if err != nil || p != answer.ProfileSHA256 {
		return ProfileDigests{}, errors.New("KIFF's words: the profile's digest isn't the profile sent")
	}
	w, err := CanonicalSHA256(answer.Words)
	if err != nil || w != answer.WordsSHA256 {
		return ProfileDigests{}, errors.New("KIFF's words: the words' digest isn't the words")
	}
	return ProfileDigests{ProfileSHA256: p, WordsSHA256: w}, nil
}

// CanonicalSHA256 is a JSON value's digest as KIFF computes it: SHA-256 of
// its RFC 8785 form, in lowercase hex. Numbers are integers here (a profile
// or KIFF's words carry no other): one with a fraction or an exponent is
// refused rather than written another way.
func CanonicalSHA256(raw json.RawMessage) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "", err
	}
	if dec.More() {
		return "", errors.New("more than one JSON value")
	}
	var b strings.Builder
	if err := canonical(&b, v); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:]), nil
}

var integer = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

func canonical(b *strings.Builder, v any) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case json.Number:
		s := x.String()
		if !integer.MatchString(s) || len(strings.TrimPrefix(s, "-")) > 15 {
			return fmt.Errorf("the number %s isn't a plain integer", s)
		}
		if s == "-0" {
			s = "0"
		}
		b.WriteString(s)
	case string:
		canonicalString(b, x)
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := canonical(b, e); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		// RFC 8785: keys in the order of their UTF-16 code units.
		sort.Slice(keys, func(i, j int) bool { return utf16Less(keys[i], keys[j]) })
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			canonicalString(b, k)
			b.WriteByte(':')
			if err := canonical(b, x[k]); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	default:
		return fmt.Errorf("unexpected JSON value %T", v)
	}
	return nil
}

func canonicalString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

func utf16Less(a, b string) bool {
	x, y := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return len(x) < len(y)
}

// readCatalog reads a signed-in connector grant's tool catalog, every page,
// as planque wants before it selects any, and fails when a tool wanted isn't
// one it offers (one the sign-in's access can't run is listed apart, with
// why).
func (a Account) readCatalog(ctx context.Context, grant string, want []ConnectorTool) error {
	offered := map[string]bool{}
	why := map[string]string{}
	cursor := ""
	for page := 0; ; page++ {
		if page == 20 {
			return errors.New("reading the app's tool catalog: more than 20 pages")
		}
		path := a.Phone.AccountPath() + "/grants/" + url.PathEscape(grant) + "/catalog"
		if cursor != "" {
			path += "?cursor=" + url.QueryEscape(cursor)
		}
		r, err := a.Setup.Do(ctx, http.MethodGet, path, nil)
		if err != nil {
			return fmt.Errorf("reading the app's tool catalog: %w", err)
		}
		if err := r.Err(); err != nil {
			return fmt.Errorf("reading the app's tool catalog: %w", err)
		}
		for _, key := range []string{"tools", "unusable"} {
			list, _ := r.Body[key].([]any)
			for _, x := range list {
				t, _ := x.(map[string]any)
				for _, k := range []string{"name", "slug"} {
					if n, _ := t[k].(string); n != "" {
						if key == "tools" {
							offered[n] = true
						} else {
							why[n], _ = t["why"].(string)
						}
					}
				}
			}
		}
		cursor, _ = r.Body["next_cursor"].(string)
		if cursor == "" {
			break
		}
	}
	for _, t := range want {
		if offered[t.Slug] {
			continue
		}
		if w, ok := why[t.Slug]; ok {
			return fmt.Errorf("the app's catalog can't run %s: %s", t.Slug, w)
		}
		return fmt.Errorf("the app's catalog doesn't offer %s", t.Slug)
	}
	return nil
}
