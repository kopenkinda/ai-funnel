package funnel

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	core "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestBudgetPeriods(t *testing.T) {
	d := diskState{KeyDaily: map[string]DailyUsage{}}
	// A Sunday, the Monday after it, and the Thursday that starts a new month.
	for _, day := range []string{"2026-09-27", "2026-09-28", "2026-10-01"} {
		at, _ := time.Parse(time.DateOnly, day)
		usageSeries{d.KeyDaily, false, true}.add(RequestLog{At: at, Provider: "codex", KeyID: "key", Tokens: &Tokens{Total: 10}, Cost: &Cost{Max: 1, Priced: true}})
		usageSeries{d.KeyDaily, false, true}.add(RequestLog{At: at, Provider: "custom", KeyID: "other", Tokens: &Tokens{Total: 99}, Cost: &Cost{Max: 99, Priced: true}})
	}
	at := time.Date(2026, 10, 1, 23, 59, 0, 0, time.UTC)
	for period, want := range map[string]struct {
		tokens int64
		resets string
	}{"day": {10, "2026-10-02"}, "week": {20, "2026-10-05"}, "month": {10, "2026-11-01"}} {
		used := d.periodUsage("key", period, at)
		_, resets := budgetPeriod(period, at)
		if used.Tokens != want.tokens || used.USD != float64(want.tokens)/10 || resets.Format(time.DateOnly) != want.resets {
			t.Errorf("%s: %+v, resets %s", period, used, resets)
		}
	}
}

func TestKeyBudget(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"usage":{"prompt_tokens":600000,"completion_tokens":400000,"total_tokens":1000000}}`)
	}))
	defer upstream.Close()
	store, err := NewStore(t.TempDir(), "budget-test-dashboard-key")
	if err != nil {
		t.Fatal(err)
	}
	set := func(budget *Budget) {
		t.Helper()
		if err := store.change(func(d *diskState) error {
			d.Connections["custom"] = Connection{ID: "custom", Provider: "custom", Enabled: true, BaseURL: upstream.URL, WireAPI: customWireChat, SupportsStreaming: true, SupportsNonStreaming: true,
				Models: []string{"gpt-5.6-sol", "llama"}, CustomAccounts: []CustomAccount{{ID: "upstream", APIKey: "upstream", Enabled: true}}}
			d.Keys["client"] = Key{ID: "client", Hash: digest("sk-client"), Enabled: true, Grants: []Grant{{ConnectionID: "custom"}}, Budget: budget}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	gin.SetMode(gin.TestMode)
	a := &App{store: store, core: core.NewManager(store, nil, nil)}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, "/providers/custom/custom/v1/"+path, strings.NewReader(body))
		c.Request.Header.Set("Authorization", "Bearer sk-client")
		a.provider(c)
		return w
	}
	chat := func(body string, status int, want string) {
		t.Helper()
		if w := call("POST", "chat/completions", body); w.Code != status || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s = %d %s", body, w.Code, w.Body)
		}
	}
	usd, tokens := 1.0, int64(1_500_000)

	// The request that crosses the limit finishes, and the next one is refused.
	set(&Budget{Period: "day", USD: &usd})
	chat(`{"model":"gpt-5.6-sol"}`, 200, "usage")
	chat(`{"model":"gpt-5.6-sol"}`, 429, `"usage_limit_reached"`)
	if w := call("POST", "chat/completions", `{"model":"gpt-5.6-sol"}`); w.Header().Get("X-Should-Retry") != "false" {
		t.Fatal("clients would retry a used-up budget")
	}
	if w := call("GET", "models", ""); w.Code != 200 {
		t.Fatalf("listing models: %d %s", w.Code, w.Body)
	}

	// Usage that could never count is refused instead of being free.
	set(&Budget{Period: "month", Tokens: &tokens})
	chat(`{"model":"llama","stream":true}`, 400, "include_usage")
	chat(`{"model":"llama"}`, 200, "usage")
	chat(`{"model":"llama"}`, 429, "1500000 tokens a month")
	set(&Budget{Period: "day", USD: &usd})
	chat(`{"model":"llama"}`, 403, "price of llama is unknown")
	chat(`{"model":"gpt-5.6-sol","service_tier":"scale"}`, 403, "with scale service")
	chat(`{"model":"gpt-5.6-sol","service_tier":"flex"}`, 429, "$1.00 a day")
	set(nil)
	chat(`{"model":"llama"}`, 200, "usage")
}
