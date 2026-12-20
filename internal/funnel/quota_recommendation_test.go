package funnel

import (
	"testing"
	"time"

	core "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestCalculateQuotaRecommendationUsesGrantedQuotaAndKeyPace(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	reset := at.Add(12 * time.Hour)
	accountID := "quota-account"
	key := Key{ID: "key-1", Grants: []Grant{{ConnectionID: "codex", AccountIDs: []string{accountID}}}}
	d := diskState{
		Connections: map[string]Connection{"codex": {ID: "codex", Provider: "codex", Enabled: true}},
		Auths:       map[string]*core.Auth{accountID: {ID: accountID, Provider: "codex"}},
		Keys:        map[string]Key{"key-1": key},
		Snapshots: map[string]Snapshot{accountID: {
			At:     at.Add(-time.Minute),
			Quotas: []Quota{{Label: "7d", Remaining: ptrFloat(50), ResetsAt: &reset}},
		}},
		QuotaHistory: map[string]QuotaHistory{accountID: {QuotaSeries: QuotaSeries{
			Label:  "7d",
			Points: [][2]float64{{float64(at.Add(-12 * time.Hour).Unix()), 80}, {float64(at.Unix()), 50}},
		}}},
		KeyHourly: map[string]DailyUsage{
			at.Add(-2*time.Hour).Format(time.RFC3339) + "|codex|key-1": {Hour: at.Add(-2 * time.Hour).Format(time.RFC3339), Provider: "codex", KeyID: "key-1", UsageTotals: UsageTotals{Tokens: Tokens{Total: 10000}, Cost: Cost{Max: 4}}},
			at.Add(-time.Hour).Format(time.RFC3339) + "|codex|key-1":   {Hour: at.Add(-time.Hour).Format(time.RFC3339), Provider: "codex", KeyID: "key-1", UsageTotals: UsageTotals{Tokens: Tokens{Total: 10000}, Cost: Cost{Max: 4}}},
		},
	}
	result := calculateQuotaRecommendation(d, key.Grants, key.ID, at)
	if !result.Available || result.Tokens == 0 || result.CostUSD == 0 || !result.ResetsAt.Equal(reset) {
		t.Fatalf("unexpected recommendation: %+v", result)
	}
	if *result.Weekly != (quotaCap{Tokens: 200000, CostUSD: 80}) || *result.Monthly != *result.Weekly {
		t.Fatalf("reset exactly at Monday midnight: %+v %+v", result.Weekly, result.Monthly)
	}
	paces := quotaPaces(d, at)
	boundary := recommendWindow(d, paces, key.Grants[0], key.ID, at, reset.Add(time.Second), 20)
	if *boundary.Weekly != (quotaCap{Tokens: 100000, CostUSD: 40}) || *boundary.Monthly != *result.Monthly {
		t.Fatalf("Monday reset not accounted for: %+v %+v", boundary.Weekly, boundary.Monthly)
	}
	newYear := time.Date(2027, 1, 1, 0, 0, 1, 0, time.UTC)
	boundary = recommendWindow(d, paces, key.Grants[0], key.ID, at, newYear, 60)
	if *boundary.Weekly != (quotaCap{Tokens: 200000, CostUSD: 80}) || *boundary.Monthly != (quotaCap{Tokens: 300000, CostUSD: 120}) {
		t.Fatalf("year boundary: %+v %+v", boundary.Weekly, boundary.Monthly)
	}
	shortReset := at.Add(time.Hour)
	snapshot := d.Snapshots[accountID]
	snapshot.Quotas = append(snapshot.Quotas, Quota{Label: "5h", Remaining: ptrFloat(5), ResetsAt: &shortReset})
	d.Snapshots[accountID] = snapshot
	if calculateQuotaRecommendation(d, key.Grants, key.ID, at).Available {
		t.Fatal("missing short window history was ignored")
	}
	delete(d.QuotaHistory, accountID)
	d.recordQuota(accountID, []Quota{{Label: "7d", Remaining: ptrFloat(55)}, {Label: "5h", Remaining: ptrFloat(15)}}, at.Add(-time.Hour))
	d.recordQuota(accountID, snapshot.Quotas, at)
	result = calculateQuotaRecommendation(d, key.Grants, key.ID, at)
	if !result.Available || result.Tokens != 5000 || result.CostUSD != 2 || !result.ResetsAt.Equal(shortReset) {
		t.Fatalf("short window did not constrain recommendation: %+v", result)
	}
	if *result.Weekly != (quotaCap{Tokens: 5000, CostUSD: 2}) || *result.Monthly != *result.Weekly {
		t.Fatal("short window did not constrain longer caps")
	}
}

func TestPeriodCapAccountsForUsageBeforeRenewal(t *testing.T) {
	pace := quotaKeyPace{Tokens: 10000, Cost: 4}
	used := KeyBudgetUsage{Tokens: 50000, CostMicros: 20000000}
	if got := periodCap(pace, 150000, 60, 168, 2, used); *got != (quotaCap{Tokens: 100000, CostUSD: 40}) {
		t.Fatalf("already charged usage not included: %+v", got)
	}
	if got := periodCap(pace, 10000, 4, 168, 2, used); *got != (quotaCap{Tokens: 10000, CostUSD: 4}) {
		t.Fatalf("next period exceeds remaining capacity: %+v", got)
	}
}

func TestCalculateQuotaRecommendationRejectsStaleProviderSnapshot(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	key := Key{ID: "key-1", Grants: []Grant{{ConnectionID: "codex", AccountIDs: []string{"account"}}}}
	d := diskState{
		Connections: map[string]Connection{"codex": {ID: "codex", Provider: "codex", Enabled: true}},
		Auths:       map[string]*core.Auth{"account": {ID: "account", Provider: "codex"}},
		Keys:        map[string]Key{"key-1": key},
		Snapshots: map[string]Snapshot{"account": {
			At: at.Add(-2 * time.Hour),
		}},
	}
	result := calculateQuotaRecommendation(d, key.Grants, key.ID, at)
	if result.Available || result.Reason == "" {
		t.Fatalf("stale snapshot should not produce a recommendation: %+v", result)
	}
}

func TestCappedKeyAllowanceUsesRemainingExistingBudget(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	limit := int64(1_000)
	key := Key{ID: "peer", DailyTokenLimit: &limit}
	d := diskState{
		Keys: map[string]Key{key.ID: key},
		KeyBudgetUsage: map[string]KeyBudgetUsage{
			budgetDayKey(key.ID, at.Format(time.DateOnly)): {Tokens: 250},
		},
		KeyBudgetReservations: map[string]KeyBudgetReservation{
			"pending": {KeyID: key.ID, Day: at.Format(time.DateOnly), Month: at.Format("2006-01"), Tokens: 250},
		},
	}
	if got := cappedKeyAllowance(d, key, at, 12, true, 100); got != 500 {
		t.Fatalf("remaining key allowance = %v, want 500", got)
	}
}

func ptrFloat(value float64) *float64 { return &value }
