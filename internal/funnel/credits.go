package funnel

import (
	"context"
	"encoding/json"

	core "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// Check live subscription windows before each execution, retry, and WebSocket
// turn. Funded accounts remain eligible until a subscription limit is reached.
// Concurrent requests and delayed usage reporting may spend some credits.
func (a *App) codexSubscriptionAvailable(ctx context.Context, auth *core.Auth) bool {
	status, body, err := a.accountRequest(ctx, auth, "GET", "https://chatgpt.com/backend-api/wham/usage", nil)
	if err != nil || status != 200 {
		return false
	}
	var usage map[string]any
	return json.Unmarshal(body, &usage) == nil && codexAllowance(usage)
}

// codexAllowance reports whether a usage response shows allowance left in every
// account-wide window. Anything missing or unreadable counts as none. Code
// review and single-model limits are separate.
func codexAllowance(usage map[string]any) bool {
	limits := object(usage["rate_limit"])
	allowed, reached := limits["allowed"], limits["limit_reached"]
	if (allowed != nil && allowed != true) || (reached != nil && reached != false) {
		return false
	}
	reported := false
	for _, field := range []string{"primary_window", "secondary_window"} {
		if limits[field] == nil {
			continue
		}
		used, ok := object(limits[field])["used_percent"].(float64)
		if !ok || used < 0 || used >= 100 {
			return false
		}
		reported = true
	}
	return reported
}
