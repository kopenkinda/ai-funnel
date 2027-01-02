package funnel

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	core "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestSharedURLRouting(t *testing.T) {
	store, err := NewStore(t.TempDir(), "shared-url-dashboard-key")
	if err != nil {
		t.Fatal(err)
	}
	// Each upstream answers with its own name.
	add := func(name, wire string, age time.Duration, models ...string) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"id":"`+name+`"}`) }))
		t.Cleanup(upstream.Close)
		if err := store.change(func(d *diskState) error {
			d.Connections[name] = Connection{ID: name, Provider: "custom", Enabled: true, BaseURL: upstream.URL, WireAPI: wire, SupportsNonStreaming: true, SupportsStreaming: true, SupportsWebSockets: true,
				Models: models, CreatedAt: now().Add(-age), CustomAccounts: []CustomAccount{{ID: name + "-key", APIKey: "upstream", Enabled: true}}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("newer", customWireResponses, time.Hour, "both", "newer-only")
	add("older", customWireResponses, 2*time.Hour, "both", "older-only")
	add("chat", customWireChat, 3*time.Hour, "both", "chat-only")
	grant := func(grants ...Grant) {
		t.Helper()
		if err := store.change(func(d *diskState) error {
			d.Keys["client"] = Key{ID: "client", Hash: digest("sk-client"), Enabled: true, Grants: grants}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	gin.SetMode(gin.TestMode)
	a := &App{store: store, core: core.NewManager(store, nil, nil)}
	call := func(method, path, body string, upgrade bool) (int, string) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, "/providers/v1/"+path, strings.NewReader(body))
		c.Request.Header.Set("Authorization", "Bearer sk-client")
		if upgrade {
			c.Request.Header.Set("Connection", "upgrade")
			c.Request.Header.Set("Upgrade", "websocket")
		}
		a.provider(c)
		return w.Code, w.Body.String()
	}
	route := func(path, model string, status int, want string) {
		t.Helper()
		if got, body := call("POST", path, `{"model":"`+model+`"}`, false); got != status || !strings.Contains(body, want) {
			t.Fatalf("%s %s = %d %s", path, model, got, body)
		}
	}

	all := []Grant{{ConnectionID: "newer"}, {ConnectionID: "older"}, {ConnectionID: "chat"}}
	grant(all...)
	route("responses", "both", 200, `"older"`)
	route("responses", "newer-only", 200, `"newer"`)
	route("chat/completions", "both", 200, `"chat"`)
	route("responses", "chat-only", 403, "not available")
	route("messages", "both", 404, "serves this API")
	if status, body := call("GET", "responses", "", true); status != 426 {
		t.Fatalf("WebSocket with two connections: %d %s", status, body)
	}

	// A paused connection is an error, not a reason to use another provider.
	if err := store.change(func(d *diskState) error {
		conn := d.Connections["older"]
		conn.Enabled = false
		d.Connections["older"] = conn
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	route("responses", "both", 503, "paused")

	// The key's own model limit decides too.
	grant(Grant{ConnectionID: "older", Models: []string{"older-only"}}, all[0], Grant{ConnectionID: "chat", Models: []string{"chat-only"}})
	route("responses", "both", 200, `"newer"`)
	// One connection that can't be used must not hide the others' models.
	if err := store.change(func(d *diskState) error {
		d.Connections["claude"] = Connection{ID: "claude", Provider: "claude", Enabled: true}
		k := d.Keys["client"]
		k.Grants = append(k.Grants, Grant{ConnectionID: "claude", AccountIDs: []string{"removed"}})
		d.Keys["client"] = k
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	status, body := call("GET", "models", "", false)
	var list struct{ Data []struct{ ID string } }
	if _ = json.Unmarshal([]byte(body), &list); status != 200 || len(list.Data) != 3 || list.Data[0].ID != "chat-only" {
		t.Fatalf("models: %d %s", status, body)
	}
}
