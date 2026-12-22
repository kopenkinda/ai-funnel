package funnel

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type quotaWidgetItem struct {
	Provider  string     `json:"provider"`
	Quota     string     `json:"quota"`
	Remaining *float64   `json:"remaining"`
	ResetsAt  *time.Time `json:"resetsAt"`
	FreshAt   *time.Time `json:"freshAt,omitempty"`
	Stale     bool       `json:"stale"`
}

func (a *App) dashboardQuotaWidget(c *gin.Context) {
	switch c.Request.Method {
	case http.MethodGet:
		config := a.store.read().QuotaWidget
		if config == nil {
			c.JSON(http.StatusOK, gin.H{"active": false, "windows": []QuotaWidgetWindow{}})
			return
		}
		c.JSON(http.StatusOK, gin.H{"active": config.TokenHash != "", "windows": config.Windows})
	case http.MethodPost:
		var body struct {
			Windows []QuotaWidgetWindow `json:"windows"`
		}
		if !decode(c, &body) {
			return
		}
		if len(body.Windows) == 0 || len(body.Windows) > 100 {
			fail(c, http.StatusBadRequest, "Select between 1 and 100 provider quota windows.")
			return
		}
		value := "sw-" + token()
		at := now().UTC()
		invalid := false
		if err := a.store.change(func(d *diskState) error {
			if err := quotaWidgetWindowsValid(*d, body.Windows); err != nil {
				invalid = true
				return err
			}
			windows := slices.Clone(body.Windows)
			d.QuotaWidget = &QuotaWidgetConfig{TokenHash: digest(value), Windows: windows, CreatedAt: at}
			return nil
		}); err != nil {
			if invalid {
				fail(c, http.StatusBadRequest, "A selected provider quota window is invalid or no longer available.")
			} else {
				fail(c, http.StatusInternalServerError, "Could not save application state.")
			}
			return
		}
		c.JSON(http.StatusCreated, gin.H{"path": "/widget/quota#" + value})
	case http.MethodDelete:
		if !a.save(c, func(d *diskState) error {
			d.QuotaWidget = nil
			return nil
		}) {
			return
		}
		c.JSON(http.StatusOK, gin.H{"revoked": true})
	default:
		c.Header("Allow", "GET, POST, DELETE")
		fail(c, http.StatusMethodNotAllowed, "Method not allowed.")
	}
}

func validQuotaWidgetWindow(d diskState, selected QuotaWidgetWindow) bool {
	connection, ok := d.Connections[selected.ConnectionID]
	if !ok || connection.isCustom() {
		return false
	}
	auth, ok := d.Auths[selected.AccountID]
	if !ok || auth == nil || auth.Provider != connection.Provider || d.Archived[selected.AccountID] {
		return false
	}
	snapshot, ok := d.Snapshots[selected.AccountID]
	if !ok || snapshot.At.IsZero() || snapshot.Error != "" {
		return false
	}
	for _, quota := range snapshot.Quotas {
		if quota.Label == selected.Label && quota.Remaining != nil && quota.ResetsAt != nil {
			return true
		}
	}
	return false
}

func (a *App) quotaWidgetData(c *gin.Context) {
	c.Header("Vary", "Authorization")
	if c.Request.Method != http.MethodGet {
		c.Header("Allow", http.MethodGet)
		fail(c, http.StatusMethodNotAllowed, "Widget data is read-only.")
		return
	}
	value := bearer(c.Request)
	d := a.store.read()
	config := d.QuotaWidget
	if config == nil || len(value) != 67 || !strings.HasPrefix(value, "sw-") || subtle.ConstantTimeCompare([]byte(config.TokenHash), []byte(digest(value))) != 1 {
		fail(c, http.StatusUnauthorized, "This provider quota widget link is invalid or revoked.")
		return
	}
	at := now().UTC()
	items := make([]quotaWidgetItem, 0, len(config.Windows))
	for _, selected := range config.Windows {
		connection, ok := d.Connections[selected.ConnectionID]
		auth := d.Auths[selected.AccountID]
		if !ok || auth == nil || auth.Provider != connection.Provider || d.Archived[selected.AccountID] {
			continue
		}
		snapshot, ok := d.Snapshots[selected.AccountID]
		if !ok || snapshot.At.IsZero() {
			items = append(items, quotaWidgetItem{Provider: connection.Provider, Quota: selected.Label, Stale: true})
			continue
		}
		found := false
		for _, quota := range snapshot.Quotas {
			if quota.Label == selected.Label {
				stale := snapshot.Error != "" || at.Sub(snapshot.At) > time.Hour || quota.ResetsAt == nil || !quota.ResetsAt.After(at)
				items = append(items, quotaWidgetItem{Provider: connection.Provider, Quota: quota.Label, Remaining: quota.Remaining, ResetsAt: quota.ResetsAt, FreshAt: &snapshot.At, Stale: stale})
				found = true
				break
			}
		}
		if !found {
			items = append(items, quotaWidgetItem{Provider: connection.Provider, Quota: selected.Label, FreshAt: &snapshot.At, Stale: true})
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"generatedAt": at, "quotas": items})
}

func (w QuotaWidgetWindow) key() string {
	return w.ConnectionID + "|" + w.AccountID + "|" + w.Label
}

func quotaWidgetWindowsValid(d diskState, windows []QuotaWidgetWindow) error {
	seen := map[string]bool{}
	for _, window := range windows {
		if strings.TrimSpace(window.ConnectionID) == "" || strings.TrimSpace(window.AccountID) == "" || strings.TrimSpace(window.Label) == "" || seen[window.key()] {
			return fmt.Errorf("invalid or duplicate quota widget selection")
		}
		seen[window.key()] = true
		if !validQuotaWidgetWindow(d, window) {
			return fmt.Errorf("selected provider quota window is unavailable")
		}
	}
	return nil
}
