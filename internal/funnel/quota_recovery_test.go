package funnel

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	core "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// OpenAI can restore an account's allowance before the reset time its 429 gave.
func TestCodexQuotaRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		store, err := NewStore(t.TempDir(), "test-dashboard-key")
		if err != nil {
			t.Fatal(err)
		}
		m := core.NewManager(store, nil, nil)
		auth, err := m.Register(ctx, &core.Auth{ID: "quota-recovery", Provider: "codex", Metadata: map[string]any{"account_id": "test"}})
		if err != nil {
			t.Fatal(err)
		}
		x := &captureExecutor{creditUsage: map[string]string{}}
		m.RegisterExecutor(x)
		app := &App{store: store, core: m}
		refresh := func(body string) {
			x.creditUsage[auth.ID] = body
			current, _ := m.GetByID(auth.ID)
			app.refreshAccount(ctx, Connection{ID: "codex", Provider: "codex", Enabled: true}, current)
		}
		const exhausted = `{"rate_limit":{"primary_window":{"limit_window_seconds":604800,"used_percent":100}}}`
		const almost = `{"rate_limit":{"primary_window":{"limit_window_seconds":604800,"used_percent":97}}}`
		const restored = `{"rate_limit":{"primary_window":{"limit_window_seconds":604800,"used_percent":0}}}`
		const model = "gpt-6.3-astra"
		limit := func() {
			wait := 6 * 24 * time.Hour
			m.MarkResult(ctx, core.Result{AuthID: auth.ID, Provider: "codex", Model: model, CredentialScope: true, RetryAfter: &wait, Error: &core.Error{HTTPStatus: 429, Message: "usage_limit_reached"}})
		}
		check := func(when string, want bool) {
			t.Helper()
			current, _ := m.GetByID(auth.ID)
			state := current.ModelStates[model]
			if current.Unavailable != want || current.Quota.Exceeded != want || (state != nil && state.Unavailable) != want {
				t.Fatalf("%s: expected cooldown %v, got unavailable=%v quota=%v model=%v", when, want, current.Unavailable, current.Quota.Exceeded, state)
			}
		}

		// The last read before a 429 usually still shows a little left.
		refresh(almost)
		limit()
		refresh(almost)
		check("usage lagging behind a new 429", true)
		time.Sleep(cooldownSettles)
		refresh(exhausted)
		check("still exhausted", true)
		refresh("invalid JSON")
		check("failed read", true)
		refresh(restored)
		check("restored early", false)

		// A newer 429 survives the next read, but not every read after it.
		limit()
		refresh(restored)
		check("newer 429", true)
		time.Sleep(cooldownSettles)
		refresh(restored)
		check("restored again", false)
	})
}
