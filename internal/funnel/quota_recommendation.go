package funnel

import (
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
)

type quotaRecommendation struct {
	Available bool      `json:"available"`
	Reason    string    `json:"reason,omitempty"`
	Tokens    int64     `json:"tokens,omitempty"`
	CostUSD   float64   `json:"costUSD,omitempty"`
	Weekly    *quotaCap `json:"weekly,omitempty"`
	Monthly   *quotaCap `json:"monthly,omitempty"`
	ResetsAt  time.Time `json:"resetsAt,omitempty"`
}

type quotaCap struct {
	Tokens  int64   `json:"tokens"`
	CostUSD float64 `json:"costUSD"`
}

func (cap *quotaCap) constrain(other *quotaCap) {
	cap.Tokens = min(cap.Tokens, other.Tokens)
	cap.CostUSD = min(cap.CostUSD, other.CostUSD)
}

func periodCap(pace quotaKeyPace, tokens, cost, hours, periods float64, used KeyBudgetUsage) *quotaCap {
	limit := func(available, spent, rate float64) float64 {
		cap := min(rate*hours, (available+spent)/periods)
		if periods > 1 {
			cap = min(cap, available/(periods-1))
		}
		return cap
	}
	return &quotaCap{
		Tokens:  int64(math.Floor(limit(tokens, float64(used.Tokens), pace.Tokens)/1000)) * 1000,
		CostUSD: math.Floor(limit(cost, float64(used.CostMicros)/1e6, pace.Cost)*100) / 100,
	}
}

func quotaHistoryRate(series QuotaSeries, at time.Time) (float64, bool) {
	cutoff := at.Add(-24 * time.Hour).Unix()
	points := make([][2]float64, 0, len(series.Points))
	for _, point := range series.Points {
		if int64(point[0]) >= cutoff && int64(point[0]) <= at.Unix() {
			points = append(points, point)
		}
	}
	if len(points) < 2 {
		return 0, false
	}
	span := float64(points[len(points)-1][0]-points[0][0]) / 3600
	if span < 0.25 {
		return 0, false
	}
	used := 0.0
	for index := 1; index < len(points); index++ {
		used += math.Max(0, points[index-1][1]-points[index][1])
	}
	return used / span, true
}

func seriesForQuota(history QuotaHistory, label string) (QuotaSeries, bool) {
	if history.Label == label {
		return history.QuotaSeries, true
	}
	for _, scope := range history.Scopes {
		if scope.Label == label {
			return scope, true
		}
	}
	for _, shorter := range history.Shorter {
		if shorter.Label == label {
			return shorter, true
		}
	}
	return QuotaSeries{}, false
}

type quotaKeyPace struct {
	Tokens   float64 `json:"tokens"`
	Cost     float64 `json:"costUSD"`
	Requests float64 `json:"requests"`
	first    time.Time
	unpriced bool
}

func quotaPaces(d diskState, at time.Time) map[string]map[string]quotaKeyPace {
	cutoff := at.Add(-24 * time.Hour)
	result := map[string]map[string]quotaKeyPace{}
	for _, row := range d.KeyHourly {
		if row.Provider != "codex" && row.Provider != "claude" {
			continue
		}
		hour, err := time.Parse(time.RFC3339, row.Hour)
		if err != nil || hour.Before(cutoff) || hour.After(at) {
			continue
		}
		if result[row.KeyID] == nil {
			result[row.KeyID] = map[string]quotaKeyPace{}
		}
		pace := result[row.KeyID][row.Provider]
		if pace.first.IsZero() || hour.Before(pace.first) {
			pace.first = hour
		}
		pace.Tokens += float64(row.Tokens.Total)
		pace.Cost += row.Cost.Max
		pace.Requests += float64(row.Requests)
		pace.unpriced = pace.unpriced || row.Unpriced > 0
		result[row.KeyID][row.Provider] = pace
	}
	for _, providers := range result {
		for provider, pace := range providers {
			span := at.Sub(pace.first).Hours()
			if span < 0.25 || pace.Tokens <= 0 {
				delete(providers, provider)
				continue
			}
			pace.Tokens /= span
			pace.Cost /= span
			pace.Requests /= span
			providers[provider] = pace
		}
	}
	return result
}

func grantsShareAccounts(first, second Grant) bool {
	if first.ConnectionID != second.ConnectionID {
		return false
	}
	if first.AccountIDs == nil || second.AccountIDs == nil {
		return true
	}
	for _, accountID := range first.AccountIDs {
		if slices.Contains(second.AccountIDs, accountID) {
			return true
		}
	}
	return false
}

func cappedKeyAllowance(d diskState, key Key, at time.Time, horizon float64, tokens bool, pace float64) float64 {
	type limitWindow struct {
		limit      float64
		period     string
		periodHour float64
	}
	limits := []limitWindow{}
	if tokens {
		if key.DailyTokenLimit != nil {
			limits = append(limits, limitWindow{float64(*key.DailyTokenLimit), "day", 24})
		}
		if key.WeeklyTokenLimit != nil {
			limits = append(limits, limitWindow{float64(*key.WeeklyTokenLimit), "week", 168})
		}
		if key.MonthlyTokenLimit != nil {
			monthStart := time.Date(at.UTC().Year(), at.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
			monthEnd := monthStart.AddDate(0, 1, 0)
			limits = append(limits, limitWindow{float64(*key.MonthlyTokenLimit), "month", monthEnd.Sub(monthStart).Hours()})
		}
	} else {
		if key.DailyCostLimitUSD != nil {
			limits = append(limits, limitWindow{float64(usdMicrosFloor(*key.DailyCostLimitUSD)), "day", 24})
		}
		if key.WeeklyCostLimitUSD != nil {
			limits = append(limits, limitWindow{float64(usdMicrosFloor(*key.WeeklyCostLimitUSD)), "week", 168})
		}
		if key.MonthlyCostLimitUSD != nil {
			monthStart := time.Date(at.UTC().Year(), at.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
			monthEnd := monthStart.AddDate(0, 1, 0)
			limits = append(limits, limitWindow{float64(usdMicrosFloor(*key.MonthlyCostLimitUSD)), "month", monthEnd.Sub(monthStart).Hours()})
		}
	}
	if len(limits) == 0 {
		return pace * horizon
	}
	snapshot := keyBudgetSnapshot(d, key.ID, at)
	allowance := math.MaxFloat64
	for _, window := range limits {
		period := snapshot[window.period].(map[string]KeyBudgetUsage)
		used, reserved := period["used"], period["reserved"]
		usedAmount := float64(used.Tokens) + float64(reserved.Tokens)
		if !tokens {
			usedAmount = float64(used.CostMicros) + float64(reserved.CostMicros)
		}
		current := math.Max(0, window.limit-usedAmount)
		resetAt := snapshot[window.period+"ResetsAt"].(time.Time)
		afterReset := math.Max(0, horizon-resetAt.Sub(at).Hours())
		future := math.Ceil(afterReset/window.periodHour) * window.limit
		allowance = math.Min(allowance, current+future)
	}
	if !tokens {
		return allowance / 1_000_000
	}
	return allowance
}

func calculateQuotaRecommendation(d diskState, grants []Grant, keyID string, at time.Time) quotaRecommendation {
	if len(grants) == 0 {
		return quotaRecommendation{Reason: "Select at least one provider account."}
	}
	var result quotaRecommendation
	paces := quotaPaces(d, at)
	for _, grant := range grants {
		connection, ok := d.Connections[grant.ConnectionID]
		if !ok || connection.isCustom() {
			continue
		}
		accountIDs := grant.AccountIDs
		if accountIDs == nil {
			accountIDs = []string{}
			for accountID, auth := range d.Auths {
				if auth != nil && !auth.Disabled && auth.Provider == connection.Provider && !d.Archived[accountID] {
					accountIDs = append(accountIDs, accountID)
				}
			}
		}
		if len(accountIDs) == 0 {
			return quotaRecommendation{Reason: "The selected provider has no known accounts."}
		}
		for _, accountID := range accountIDs {
			auth := d.Auths[accountID]
			if !connection.Enabled || auth == nil || auth.Disabled || auth.Provider != connection.Provider || d.Archived[accountID] {
				return quotaRecommendation{Reason: "The selected provider account is unavailable."}
			}
			snapshot, ok := d.Snapshots[accountID]
			if !ok || snapshot.SignedOut || len(snapshot.Quotas) == 0 || snapshot.Error != "" || snapshot.At.IsZero() || at.Sub(snapshot.At) > time.Hour {
				return quotaRecommendation{Reason: "Provider quota data is missing or older than one hour."}
			}
			matched := false
			for _, quota := range snapshot.Quotas {
				scope, _, valid := quotaWindow(quota.Label)
				if !valid || scope != "" && !slices.ContainsFunc(grant.Models, func(model string) bool { return scopeMatches(scope, model) }) {
					continue
				}
				matched = true
				series, _ := seriesForQuota(d.QuotaHistory[accountID], quota.Label)
				if quota.Remaining == nil || quota.ResetsAt == nil || !quota.ResetsAt.After(at) {
					return quotaRecommendation{Reason: "A provider quota window has unknown remaining allowance or reset time."}
				}
				rate, valid := quotaHistoryRate(series, at)
				if !valid || rate <= 0 || at.Unix()-int64(series.Points[len(series.Points)-1][0]) > 3600 {
					return quotaRecommendation{Reason: "A recent provider quota consumption rate is not available."}
				}
				selected := Grant{ConnectionID: grant.ConnectionID, AccountIDs: []string{accountID}}
				window := recommendWindow(d, paces, selected, keyID, at, *quota.ResetsAt, math.Max(0, *quota.Remaining)/rate)
				if !window.Available {
					return window
				}
				if !result.Available {
					result = window
				} else {
					result.Tokens = min(result.Tokens, window.Tokens)
					result.CostUSD = min(result.CostUSD, window.CostUSD)
					result.Weekly.constrain(window.Weekly)
					result.Monthly.constrain(window.Monthly)
					if window.ResetsAt.Before(result.ResetsAt) {
						result.ResetsAt = window.ResetsAt
					}
				}
			}
			if !matched {
				return quotaRecommendation{Reason: "No matching provider quota window is available."}
			}
		}
	}
	if !result.Available {
		return quotaRecommendation{Reason: "No supported provider quota is available for these grants."}
	}
	return result
}

func recommendWindow(d diskState, paces map[string]map[string]quotaKeyPace, selected Grant, keyID string, at, resetsAt time.Time, capacityHours float64) quotaRecommendation {
	keyPaces := map[string]quotaKeyPace{}
	provider := d.Connections[selected.ConnectionID].Provider
	for _, key := range d.Keys {
		if key.ID != keyID && (!key.Enabled || key.ArchivedAt != nil || key.ExpiresAt != nil && !key.ExpiresAt.After(at)) {
			continue
		}
		if !slices.ContainsFunc(key.Grants, func(grant Grant) bool { return grantsShareAccounts(grant, selected) }) {
			continue
		}
		if pace, valid := paces[key.ID][provider]; valid {
			if pace.unpriced || pace.Cost <= 0 || len(unresolvedBudgetLimits(d, key, at)) > 0 {
				return quotaRecommendation{Reason: "Recent usage is unpriced or unresolved."}
			}
			keyPaces[key.ID] = pace
		}
	}
	if len(keyPaces) == 0 {
		return quotaRecommendation{Reason: "Recent token and cost usage is not available for this key or its granted provider keys."}
	}
	total := quotaKeyPace{}
	candidate := quotaKeyPace{}
	count := 0
	for id, pace := range keyPaces {
		total.Tokens += pace.Tokens
		total.Cost += pace.Cost
		if id == keyID {
			candidate = pace
		}
		if keyID == "" {
			candidate.Tokens += pace.Tokens
			candidate.Cost += pace.Cost
			count++
		}
	}
	if keyID != "" && candidate.Tokens <= 0 {
		return quotaRecommendation{Reason: "Recent usage for this key is not available yet."}
	}
	if keyID == "" {
		candidate.Tokens /= float64(count)
		candidate.Cost /= float64(count)
	}
	horizon := resetsAt.Sub(at).Hours()
	otherTokens, otherCost := 0.0, 0.0
	for id, pace := range keyPaces {
		if id == keyID {
			continue
		}
		key := d.Keys[id]
		hours := horizon
		if key.ExpiresAt != nil {
			hours = min(hours, key.ExpiresAt.Sub(at).Hours())
		}
		if key.DailyLimit != nil && pace.Requests > 0 {
			used := d.Usage[usageID(key.ID)]
			days := math.Ceil((at.Sub(at.UTC().Truncate(24*time.Hour)).Hours() + hours) / 24)
			requests := float64(max(0, *key.DailyLimit-used)) + (days-1)*float64(*key.DailyLimit)
			hours = min(hours, requests/pace.Requests)
		}
		hours = min(hours, cappedKeyAllowance(d, key, at, hours, true, pace.Tokens)/pace.Tokens, cappedKeyAllowance(d, key, at, hours, false, pace.Cost)/pace.Cost)
		otherTokens += pace.Tokens * hours
		otherCost += pace.Cost * hours
	}
	at = at.UTC()
	last := resetsAt.UTC().Add(-time.Nanosecond)
	days := 1 + last.Truncate(24*time.Hour).Sub(at.Truncate(24*time.Hour)).Hours()/24
	weeks := 1 + budgetWeekStart(last).Sub(budgetWeekStart(at)).Hours()/168
	months := 1 + (last.Year()-at.Year())*12 + int(last.Month()-at.Month())
	monthHours := time.Date(at.Year(), at.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day() * 24
	tokens := math.Max(0, total.Tokens*capacityHours-otherTokens)
	cost := math.Max(0, total.Cost*capacityHours-otherCost)
	var dayUsed, weekUsed, monthUsed KeyBudgetUsage
	if keyID != "" {
		snapshot := keyBudgetSnapshot(d, keyID, at)
		dayUsed = snapshot["day"].(map[string]KeyBudgetUsage)["used"]
		weekUsed = snapshot["week"].(map[string]KeyBudgetUsage)["used"]
		monthUsed = snapshot["month"].(map[string]KeyBudgetUsage)["used"]
	}
	daily := periodCap(candidate, tokens, cost, 24, days, dayUsed)
	if daily.Tokens <= 0 || daily.CostUSD <= 0 {
		return quotaRecommendation{Reason: "Recent priced token and cost usage is not available to recommend both caps safely."}
	}
	return quotaRecommendation{
		Available: true, Tokens: daily.Tokens, CostUSD: daily.CostUSD, ResetsAt: resetsAt,
		Weekly:  periodCap(candidate, tokens, cost, 168, weeks, weekUsed),
		Monthly: periodCap(candidate, tokens, cost, float64(monthHours), float64(months), monthUsed),
	}
}

func (a *App) recommendKeyBudget(c *gin.Context) {
	var body struct {
		KeyID  string  `json:"keyId"`
		Grants []Grant `json:"grants"`
	}
	if !decode(c, &body) {
		return
	}
	state := a.store.read()
	if body.KeyID != "" {
		if _, ok := state.Keys[body.KeyID]; !ok {
			fail(c, http.StatusNotFound, "Key not found.")
			return
		}
	}
	c.JSON(http.StatusOK, calculateQuotaRecommendation(state, body.Grants, body.KeyID, now().UTC()))
}
