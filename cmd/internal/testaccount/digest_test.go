package testaccount

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

type digestCase struct {
	Name   string
	View   map[string]json.RawMessage
	Digest *string
}

// digestCases are the views planque and the tafs apps hold their digests to, each a connection to be approved.
func digestCases(t *testing.T) []digestCase {
	t.Helper()
	b, err := os.ReadFile("testdata/grant-digest.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Request json.RawMessage
		Cases   []digestCase
	}
	if err := json.Unmarshal(b, &f); err != nil || len(f.Cases) == 0 {
		t.Fatal(err, len(f.Cases))
	}
	for i := range f.Cases {
		f.Cases[i].View["request"] = f.Request
	}
	return f.Cases
}

// phoneAt is a phone toward a planque that lists view, says which languages it was asked in, and takes what's approved.
func phoneAt(t *testing.T, view map[string]json.RawMessage) (p *Phone, asked, approved *[]string) {
	t.Helper()
	asked, approved = &[]string{}, &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, strings.Join(r.Header.Values("Accept-Language"), "|"))
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			*approved = append(*approved, string(b))
			_, _ = io.WriteString(w, `{"status":"connected"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"grants": []any{view}})
	}))
	t.Cleanup(srv.Close)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return NewPhone(key, srv.URL, "tnt", srv.Client()), asked, approved
}

// The phone signs what the apps sign: a digest it made itself, of the words it was shown and their language, or of the
// request alone where planque shows no digest_v. Any other view is signed on no way there is to approve it.
func TestThePhoneSignsOnlyADigestItMadeItself(t *testing.T) {
	for _, c := range digestCases(t) {
		// Beside the right one, if there is one: what the view would give read as a version the phone knows, and the request alone.
		sent := []string{"0000000000000000000000000000000000000000000000000000000000000000"}
		for _, version := range []json.RawMessage{json.RawMessage("2"), nil} {
			as := maps.Clone(c.View)
			if as["digest_v"] = version; version == nil {
				delete(as, "digest_v")
			}
			view, _ := json.Marshal(as)
			if sum, _, err := digestOf(view); err == nil {
				sent = append(sent, sum)
			}
		}
		if c.Digest != nil {
			sent = append(sent, *c.Digest)
		}
		for _, sum := range sent {
			takes := c.Digest != nil && sum == *c.Digest
			c.View["id"], c.View["status"] = json.RawMessage(`"g_02"`), json.RawMessage(`"pending"`)
			c.View["digest"], _ = json.Marshal(sum)
			p, _, approved := phoneAt(t, c.View)
			p.VendorKey, p.ApprovalKey = "a key", p.Key
			g, err := p.Grant(context.Background(), "g_02")
			if err != nil {
				t.Fatalf("%s: %v", c.Name, err)
			}
			for way, approve := range map[string]func() error{
				"an approval": func() error { _, _, err := p.ApproveSeen(context.Background(), g); return err },
				"a key":       func() error { _, err := p.GiveKey(context.Background(), g); return err },
				"a key with its Card": func() error {
					_, err := p.GiveKeyWithCard(context.Background(), p.Planque, g, "drf_1", map[string]any{})
					return err
				},
			} {
				*approved = nil
				if err := approve(); (err == nil) != takes || (len(*approved) > 0) != takes {
					t.Errorf("%s, digest %.6s, %s: %v, sent %q", c.Name, sum, way, err, *approved)
				}
			}
		}
	}
}

// Which of the two was signed is said, and planque is asked in the phone's language.
func TestThePhoneSaysWhatItSignsAndAsksInItsLanguage(t *testing.T) {
	want := map[string]string{"v1: the request alone": "the request alone, with none of its words", "v2: the French words with the request": "its words, in fr"}
	for _, c := range digestCases(t) {
		said, ok := want[c.Name]
		if !ok {
			continue
		}
		delete(want, c.Name)
		c.View["id"] = json.RawMessage(`"g_02"`)
		c.View["digest"], _ = json.Marshal(*c.Digest)
		p, asked, _ := phoneAt(t, c.View)
		p.Lang = "fr"
		p.SignPlanqueWith(p.Key)
		g, err := p.Grant(context.Background(), "g_02")
		if err != nil || g.Signs() != said || strings.Join(*asked, ",") != "fr" {
			t.Errorf("%s: says %q, asked in %q, %v", c.Name, g.Signs(), *asked, err)
		}
	}
	if len(want) > 0 {
		t.Errorf("no such cases: %v", want)
	}
}

// What a grant's request may hold is written as RFC 8785 has it; a number written another way is refused, never guessed.
func TestAPhonesCanonicalJSON(t *testing.T) {
	for in, want := range map[string]string{
		`{"b":1,"a":[true,null,-12],"é":"x"}`:    `{"a":[true,null,-12],"b":1,"é":"x"}`,
		`{"a":"<b> & \u2028 \u000b \n \" \\ ü"}`: "{\"a\":\"<b> & \u2028 \\u000b \\n \\\" \\\\ ü\"}",
		"{\"\ufb01\":1,\"\U0001f600\":2}":        "{\"\U0001f600\":2,\"\ufb01\":1}",
		`1.5`:                                    "", `1e3`: "", `-0`: "", `12345678901234567`: "",
	} {
		got, err := canonicalJSON([]byte(in))
		if (err != nil) != (want == "") || want != "" && string(got) != want {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
}

// A connection made any other way than by reading planque's list, or changed since, is none the phone has checked.
func TestAConnectionThePhoneDidntReadIsntSigned(t *testing.T) {
	for _, g := range []Grant{{ID: "g_02"}, {ID: "g_02", Digest: "d1"}, {ID: "g_02", Digest: "d1", signs: "d2"}} {
		if g.Signable() == nil {
			t.Errorf("%+v may be signed", g)
		}
	}
}
