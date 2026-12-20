package funnel

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	core "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestQuotaWidgetLifecycleAndRedaction(t *testing.T) {
	app := keyRouteFixture(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("quota widget contacted upstream") }))
	at := now().UTC()
	remaining := 42.5
	reset := at.Add(24 * time.Hour)
	if err := app.store.change(func(d *diskState) error {
		d.Connections["codex"] = Connection{ID: "codex", Provider: "codex"}
		d.Auths["private-account-id"] = &core.Auth{ID: "private-account-id", Provider: "codex"}
		d.Snapshots["private-account-id"] = Snapshot{At: at, Quotas: []Quota{{Label: "Primary 7d", Remaining: &remaining, ResetsAt: &reset}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	selection := `[ {"connectionId":"codex","accountId":"private-account-id","label":"Primary 7d"} ]`
	issue := keyRouteCall(app, "POST", "/api/quota-widget", app.store.Admin, `{"windows":`+selection+`}`)
	var created struct {
		Path string `json:"path"`
	}
	if issue.Code != http.StatusCreated || json.Unmarshal(issue.Body.Bytes(), &created) != nil {
		t.Fatalf("create: %d %s", issue.Code, issue.Body)
	}
	secret := strings.Split(created.Path, "#")[1]
	if !strings.HasPrefix(created.Path, "/widget/quota#sw-") {
		t.Fatalf("unexpected widget path: %s", created.Path)
	}
	data := keyRouteCall(app, "GET", "/widget/quota/data", secret, "")
	if legacy := keyRouteCall(app, "GET", "/quota-widget/data", secret, ""); legacy.Code != http.StatusOK {
		t.Fatalf("legacy widget status: %d", legacy.Code)
	}
	if data.Code != http.StatusOK || data.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("read: %d %s", data.Code, data.Body)
	}
	for _, private := range []string{secret, "private-account-id", "connectionId", "accountId"} {
		if strings.Contains(data.Body.String(), private) {
			t.Fatalf("widget data exposed %q: %s", private, data.Body)
		}
	}
	if response := keyRouteCall(app, "GET", "/quota-widget/data", "", ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous read: %d", response.Code)
	}
	if err := app.store.change(func(d *diskState) error {
		d.Archived = map[string]bool{"private-account-id": true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if response := keyRouteCall(app, "GET", "/quota-widget/data", secret, ""); !strings.Contains(response.Body.String(), `"quotas":[]`) {
		t.Fatalf("archived quota still visible: %s", response.Body)
	}
	if response := keyRouteCall(app, "POST", "/api/quota-widget", app.store.Admin, `{"windows":`+selection+`}`); response.Code != http.StatusBadRequest {
		t.Fatalf("archived quota accepted: %d", response.Code)
	}
	if response := keyRouteCall(app, "DELETE", "/api/quota-widget", app.store.Admin, ""); response.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", response.Code, response.Body)
	}
	if response := keyRouteCall(app, "GET", "/quota-widget/data", secret, ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("revoked read: %d", response.Code)
	}
}
