package funnel

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestConnectionIcon(t *testing.T) {
	png := "\x89PNG\r\n\x1a\nicon"
	svg := `<?xml version="1.0"?><!-- logo --><svg xmlns="http://www.w3.org/2000/svg"/>`
	pages := map[string]string{
		"https://example.com/":          `<link rel="icon" href="/small.png" sizes="32x32"><link rel="apple-touch-icon" href="/touch.png">`,
		"https://example.com/small.png": "\x89PNG\r\n\x1a\nsmall",
		"https://example.com/touch.png": png,
		"https://inline.example.org/":   `<link rel="icon" href="data:image/svg+xml,` + strings.ReplaceAll(strings.ReplaceAll(svg, `"`, "%22"), "#", "%23") + `">`,
		// A site that answers every path with its page has no icon.
		"https://html.example.net/favicon.ico": "<!doctype html><html></html>",
		"https://big.example.net/favicon.ico":  png + strings.Repeat("x", maxIconBytes),
	}
	transport := iconHTTP.Transport
	defer func() { iconHTTP.Transport = transport }()
	iconHTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.Host, "example.") || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected lookup %s %v", r.URL, r.Header)
		}
		body, ok := pages[r.URL.String()]
		status := 200
		if !ok {
			status = 404
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	for address, want := range map[string]string{
		"https://api.example.com/v1":    png,
		"http://inline.example.org/v1":  svg,
		"https://html.example.net/v1":   "",
		"https://big.example.net/v1":    "",
		"https://8.8.8.8/v1":            "",
		"http://localhost:11434/v1":     "",
		"https://missing.example.edu/v": "",
	} {
		if icon, err := findConnectionIcon(context.Background(), iconHTTP, address); string(icon) != want || (err == nil) != (want != "") {
			t.Errorf("%s: %.40q %v", address, icon, err)
		}
	}

	store, err := NewStore(t.TempDir(), "icon-test-dashboard-key")
	if err != nil {
		t.Fatal(err)
	}
	a := &App{store: store}
	if err := store.change(func(d *diskState) error {
		d.Connections["one"] = Connection{ID: "one", Provider: "custom", BaseURL: "https://api.example.com/v1", Models: []string{"m"}, SupportsStreaming: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
		c.Request.Header.Set("Authorization", "Bearer "+store.Admin)
		a.middleware(c)
		return w
	}
	icon := func() string { return connectionIconURL(store.read().Connections["one"]) }
	if w := call("POST", "/api/connections/one/icon", ""); w.Code != 200 || icon() == "" || !strings.Contains(w.Body.String(), icon()) {
		t.Fatalf("lookup: %d %s", w.Code, w.Body)
	}
	// The site controls these bytes, so they must never run as a page here.
	if w := call("GET", icon(), ""); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), []byte(png)) || w.Header().Get("Content-Type") != "image/png" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("icon: %d %v", w.Code, w.Header())
	}
	before := icon()
	clear(pages)
	if w := call("POST", "/api/connections/one/icon", ""); w.Code != 502 || icon() != before {
		t.Fatalf("failed lookup: %d, icon %q", w.Code, icon())
	}
	if call("PATCH", "/api/connections/one", `{"baseUrl":"https://api.example.com/v2"}`); icon() != before {
		t.Fatal("a new path on the same host lost the icon")
	}
	if call("PATCH", "/api/connections/one", `{"baseUrl":"https://other.example.org/v1"}`); icon() != "" {
		t.Fatal("another host kept the old icon")
	}
}

func TestIconLookupStaysOffPrivateNetworks(t *testing.T) {
	reached := false
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer server.Close()
	// localhost resolves like any other name, so this covers DNS answers too.
	address := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	if _, _, err := fetchIconResource(context.Background(), iconHTTP, address); err == nil || !strings.Contains(err.Error(), "not public") || reached {
		t.Fatalf("private address reached: %v", err)
	}
	for address, public := range map[string]bool{
		"10.0.0.1:443": false, "169.254.169.254:443": false, "100.100.100.100:443": false, "0.0.0.0:443": false,
		"[::1]:443": false, "[fd7a:115c:a1e0::1]:443": false, "[::ffff:127.0.0.1]:443": false, "[64:ff9b::a9fe:a9fe]:443": false,
		"8.8.8.8:443": true, "[2606:4700:4700::1111]:443": true,
	} {
		if err := publicAddressOnly("tcp", address, nil); (err == nil) != public {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestIconRedirects(t *testing.T) {
	// Go's client sets the header itself, so the request goes through it.
	client := *iconHTTP
	client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "api.example.com" {
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://cdn.example.net/icon.png"}}, Body: http.NoBody, Request: r}, nil
		}
		if r.Referer() != "" {
			t.Errorf("redirect told %s about %s", r.URL.Host, r.Referer())
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody, Request: r}, nil
	})
	if _, final, err := fetchIconResource(context.Background(), &client, "https://api.example.com/favicon.ico"); err != nil || final.Host != "cdn.example.net" {
		t.Fatalf("redirect: %v %v", final, err)
	}
	request, _ := http.NewRequest("GET", "http://example.com/icon.png", nil)
	if iconHTTP.CheckRedirect(request, nil) == nil {
		t.Error("followed a redirect to plain HTTP")
	}
}
