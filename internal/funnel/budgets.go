package funnel

import (
	"encoding/json"
	"fmt"
	"math"
	"time"
)

// Budget stops a key once its recorded usage in the current UTC day, week or
// month reaches a limit. It is compared with the usage the dashboard shows, so
// there is nothing else to store or reconcile. Usage is recorded when a request
// ends, so requests already running can finish over the limit.
type Budget struct {
	Period string   `json:"period"`
	USD    *float64 `json:"usd,omitempty"`
	Tokens *int64   `json:"tokens,omitempty"`
}

var budgetPeriods = []string{"day", "week", "month"}

// PeriodUsage is what a key has used since the start of a period.
type PeriodUsage struct {
	USD    float64 `json:"usd"`
	Tokens int64   `json:"tokens"`
	// Unpriced requests have no cost to count.
	Unpriced int `json:"unpriced"`
}

func (b *Budget) valid() bool {
	return b == nil || contains(budgetPeriods, b.Period) && (b.USD != nil || b.Tokens != nil) &&
		(b.USD == nil || *b.USD > 0 && !math.IsInf(*b.USD, 0)) && (b.Tokens == nil || *b.Tokens > 0)
}

// budgetPeriod returns the period's first day and the day after its last one.
// Weeks start on Monday.
func budgetPeriod(period string, at time.Time) (start, end time.Time) {
	day := at.UTC().Truncate(24 * time.Hour)
	switch period {
	case "week":
		start = day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
		return start, start.AddDate(0, 0, 7)
	case "month":
		start = day.AddDate(0, 0, 1-day.Day())
		return start, start.AddDate(0, 1, 0)
	}
	return day, day.AddDate(0, 0, 1)
}

func (d *diskState) periodUsage(keyID, period string, at time.Time) PeriodUsage {
	start, _ := budgetPeriod(period, at)
	first := start.Format(time.DateOnly)
	var used PeriodUsage
	for _, v := range d.KeyDaily {
		if v.KeyID == keyID && v.Day >= first {
			// The upper estimate, including requests that reported no usage.
			used.USD += v.Cost.Max + v.Cost.Estimate
			used.Tokens += v.Tokens.Total
			used.Unpriced += v.Unpriced - v.Estimated
		}
	}
	return used
}

// requestTier returns the service tier a request asks for, which sets its
// price. Claude calls its faster tier a speed.
func requestTier(provider string, body []byte) string {
	// A map keeps field names exact, as upstreams read them.
	var fields map[string]any
	_ = json.Unmarshal(body, &fields)
	if provider == "claude" {
		return str(fields["speed"])
	}
	return str(fields["service_tier"])
}

func (d *diskState) recentUsage(keyID string) map[string]PeriodUsage {
	recent := map[string]PeriodUsage{}
	for _, period := range budgetPeriods {
		recent[period] = d.periodUsage(keyID, period, now())
	}
	return recent
}

// checkBudget returns the error for a request the key's budget does not allow.
func (d *diskState) checkBudget(k Key, provider, model, tier string, at time.Time) (status int, message string) {
	b := k.Budget
	if b == nil {
		return 0, ""
	}
	if b.USD != nil && !estimateCost(provider, model, tier, Tokens{}, at).Priced {
		if tier != "" {
			model += " with " + tier + " service"
		}
		return 403, fmt.Sprintf("This key has a cost budget, and the price of %s is unknown. Use another model, or give the key a token budget.", model)
	}
	used, limit := d.periodUsage(k.ID, b.Period, at), ""
	if b.USD != nil && used.USD >= *b.USD {
		limit = fmt.Sprintf("$%.2f", *b.USD)
	} else if b.Tokens != nil && used.Tokens >= *b.Tokens {
		limit = fmt.Sprintf("%d tokens", *b.Tokens)
	} else {
		return 0, ""
	}
	_, resets := budgetPeriod(b.Period, at)
	return 429, fmt.Sprintf("This key has used its budget of %s a %s. It resets on %s UTC.", limit, b.Period, resets.Format("2 January 2006 at 15:04"))
}
