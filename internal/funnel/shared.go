package funnel

import (
	"cmp"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
)

// The shared URL, /providers/v1, serves every connection a client key may use. The
// request decides the connection: its path names the API, and its model picks
// between connections that serve the same API. The choice depends on nothing
// else, so a request never moves to another provider because one is busy,
// paused or out of quota.

func (d diskState) keyByValue(value string) (Key, bool) {
	hash := digest(value)
	for _, k := range d.Keys {
		if value != "" && k.Hash == hash {
			return k, true
		}
	}
	return Key{}, false
}

func (k Key) grant(connectionID string) (Grant, bool) {
	i := slices.IndexFunc(k.Grants, func(g Grant) bool { return g.ConnectionID == connectionID })
	if i < 0 {
		return Grant{}, false
	}
	return k.Grants[i], true
}

// grantedModels lists the connection's models that the grant allows, with the
// provider's display names where it has them.
func (a *App) grantedModels(c *gin.Context, conn Connection, grant Grant) ([]string, map[string]string, error) {
	models, names := conn.Models, map[string]string{}
	if !conn.isCustom() {
		var err error
		if models, names, err = a.providerModels(c.Request.Context(), conn.Provider, grant.AccountIDs); err != nil {
			return nil, nil, err
		}
	}
	return slices.DeleteFunc(slices.Clone(models), func(id string) bool {
		return grant.Models != nil && !contains(grant.Models, id)
	}), names, nil
}

// sharedConnection picks the connection for a request. authorizeProvider then
// checks the key, as it does for a connection's own URL.
func (a *App) sharedConnection(c *gin.Context, value, path, model string, isWS bool) (Connection, int, string) {
	d := a.store.read()
	key, ok := d.keyByValue(value)
	if !ok {
		return Connection{}, 401, "Supply a valid client key."
	}
	var serving []Connection
	for _, conn := range d.sortedConnections() {
		if _, granted := key.grant(conn.ID); granted && allowedPath(conn.Provider, path, "POST") &&
			(!conn.isCustom() || (path == "/v1/responses") == (conn.WireAPI == customWireResponses)) {
			serving = append(serving, conn)
		}
	}
	if len(serving) == 0 {
		return Connection{}, 404, "No connection this key can use serves this API."
	}
	// A socket opens before it names a model. Codex answers 426 by using HTTP.
	if isWS && (len(serving) > 1 || serving[0].isCustom() && !serving[0].SupportsWebSockets) {
		return Connection{}, 426, "This key needs HTTP here. For a WebSocket, use the URL of one connection that supports them."
	}
	if len(serving) > 1 {
		for _, conn := range serving {
			grant, _ := key.grant(conn.ID)
			models, _, err := a.grantedModels(c, conn, grant)
			if err != nil {
				return Connection{}, 502, "Provider model catalog unavailable."
			}
			if contains(models, model) {
				return conn, 200, ""
			}
		}
	}
	return serving[0], 200, ""
}

// sharedModels lists the models of every active connection the key may use, in
// a shape that both OpenAI and Anthropic clients read.
func (a *App) sharedModels(c *gin.Context, value string) {
	started := time.Now()
	d := a.store.read()
	key, _ := d.keyByValue(value)
	conns := slices.DeleteFunc(d.sortedConnections(), func(conn Connection) bool {
		_, granted := key.grant(conn.ID)
		return !granted || !conn.Enabled
	})
	// One connection stands for the list in the key's checks and its activity.
	var first Connection
	if len(conns) > 0 {
		first = conns[0]
	}
	_, _, keyID, status, message := a.authorizeProvider(first.Provider, first.ID, value, "", true, nil, nil)
	entry := RequestLog{ID: token()[:24], At: now(), ConnectionID: first.ID, Provider: first.Provider, KeyID: keyID, Status: status, Transport: "HTTP"}
	if status != 200 {
		if keyID != "" {
			entry.ErrorCode = "access_denied"
			a.logRequest(entry)
		}
		fail(c, status, message)
		return
	}
	rows, seen := []gin.H{}, map[string]bool{}
	for _, conn := range conns {
		grant, _ := key.grant(conn.ID)
		models, names, err := a.grantedModels(c, conn, grant)
		if err != nil {
			fail(c, 502, "Provider model catalog unavailable.")
			return
		}
		for _, id := range models {
			if !seen[id] {
				seen[id] = true
				rows = append(rows, gin.H{"id": id, "object": "model", "type": "model", "display_name": cmp.Or(names[id], id)})
			}
		}
	}
	c.JSON(200, gin.H{"object": "list", "data": rows, "has_more": false, "first_id": nil, "last_id": nil})
	entry.Tokens, entry.Cost = modelDiscoveryUsage()
	entry.DurationMs = time.Since(started).Milliseconds()
	a.logRequest(entry)
}
