package testaccount

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// openPage is planque's "open tafs" page as server.go's openTmpl writes it
// for an Android phone's finished sign-in, its pictures in it: html/template escapes the link's
// "&" as "&amp;".
func openPage(link string) string {
	return `<!doctype html><html lang="en"><meta charset="utf-8"><title>Signed in · planque</title>` +
		`<img src="data:image/png;base64,` + strings.Repeat("A", 90<<10) + `" alt="">` +
		`<h1>Signed in</h1><p>You're signed in to Desk. Open tafs to finish.</p><p><a id="open" href="` +
		strings.ReplaceAll(link, "&", "&amp;") + `">Open tafs</a></p><script>location.href=document.getElementById("open").href;</script>`
}

// signInWorld is a vendor whose authorize page sends the browser to planque's
// callback, and planque, which ends the sign-in with callback.
func signInWorld(t *testing.T, callback http.HandlerFunc) (vendor, planque *httptest.Server) {
	t.Helper()
	planque = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/connectors/callback" {
			http.NotFound(w, r)
			return
		}
		callback(w, r)
	}))
	t.Cleanup(planque.Close)
	vendor = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, planque.URL+"/connectors/callback?state=s1&code=vendor-code", http.StatusFound)
	}))
	t.Cleanup(vendor.Close)
	old := signInTransport
	signInTransport = planque.Client().Transport
	t.Cleanup(func() { signInTransport = old })
	return vendor, planque
}

func page(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	}
}

// An Android phone's sign-in ends on planque's open page, not a redirect: the
// test's browser takes its button as the person's tap does.
func TestAnAndroidPhonesSignInEndsOnPlanquesOpenPage(t *testing.T) {
	vendor, planque := signInWorld(t, page(openPage("tafs://planque/signed-in?account=a1&confirm=abc123&grant=grt_1")))
	code, err := SignInVia(planque.URL)(context.Background(), vendor.URL+"/authorize")
	if err != nil || code != "abc123" {
		t.Fatalf("code %q, err %v: the open page's button should give the confirmation code", code, err)
	}
}

// An iPhone's sign-in ends on planque's redirect to the app, as before.
func TestAnIPhonesSignInEndsOnPlanquesRedirect(t *testing.T) {
	vendor, planque := signInWorld(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "tafs://planque/signed-in?confirm=xyz789", http.StatusFound)
	})
	for name, signIn := range map[string]func(context.Context, string) (string, error){"SignIn": SignIn, "SignInVia": SignInVia(planque.URL)} {
		if code, err := signIn(context.Background(), vendor.URL+"/authorize"); err != nil || code != "xyz789" {
			t.Errorf("%s: code %q, err %v", name, code, err)
		}
	}
}

// A page is read only from planque's host, and only for a button on the app's
// own sign-in link; anything else fails and names where it stopped, never
// with its query.
func TestASignInPageIsReadOnlyFromPlanqueForTheAppsLink(t *testing.T) {
	t.Run("a page at the vendor", func(t *testing.T) {
		vendorPage := httptest.NewTLSServer(page(openPage("tafs://planque/signed-in?confirm=abc123")))
		defer vendorPage.Close()
		_, planque := signInWorld(t, page("unused"))
		_, err := SignInVia(planque.URL)(context.Background(), vendorPage.URL+"/consent?secret=s3")
		if err == nil || !strings.Contains(err.Error(), "/consent") || strings.Contains(err.Error(), "s3") {
			t.Fatalf("err %v: a page off planque's host must fail, naming its path without its query", err)
		}
	})
	t.Run("a button to another link", func(t *testing.T) {
		for _, link := range []string{"tafs://elsewhere/signed-in?confirm=abc", "tafs://planque/other?confirm=abc", "https://example.com/signed-in?confirm=abc"} {
			vendor, planque := signInWorld(t, page(openPage(link)))
			if code, err := SignInVia(planque.URL)(context.Background(), vendor.URL+"/authorize"); err == nil {
				t.Errorf("%s: code %q: a button to anything but the app's sign-in link must fail", link, code)
			}
		}
	})
	t.Run("a planque page with no button", func(t *testing.T) {
		vendor, planque := signInWorld(t, page("<h1>Something went wrong</h1>"))
		if _, err := SignInVia(planque.URL)(context.Background(), vendor.URL+"/authorize"); err == nil || !strings.Contains(err.Error(), "no button") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("SignIn with no planque", func(t *testing.T) {
		vendor, _ := signInWorld(t, page(openPage("tafs://planque/signed-in?confirm=abc123")))
		if _, err := SignIn(context.Background(), vendor.URL+"/authorize"); err == nil || !strings.Contains(err.Error(), "/connectors/callback") || strings.Contains(err.Error(), "vendor-code") {
			t.Fatalf("err %v: SignIn takes no page, and names it without its query", err)
		}
	})
}

// NewPhone's sign-in is planque's: it reads planque's open page.
func TestANewPhoneSignsInViaItsPlanque(t *testing.T) {
	vendor, planque := signInWorld(t, page(openPage("tafs://planque/signed-in?confirm=abc123")))
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p := NewPhone(key, planque.URL, "ten_1", planque.Client())
	if code, err := p.SignIn(context.Background(), vendor.URL+"/authorize"); err != nil || code != "abc123" {
		t.Fatalf("code %q, err %v", code, err)
	}
}
