package funnel

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func TestChangesLeaveEarlierReadsAlone(t *testing.T) {
	store, err := NewStore(t.TempDir(), "synthetic-dashboard-key")
	if err != nil {
		t.Fatal(err)
	}
	at, left := now(), 80.0
	change := func(d *diskState) error {
		d.Requests = append(d.Requests[:0], RequestLog{ID: fmt.Sprint(left), At: at, KeyID: "key", Provider: "codex", Tokens: &Tokens{Total: 1}, Cost: &Cost{}})
		d.recordUsage(d.Requests[0])
		d.Connections["custom"] = Connection{ID: "custom", CustomAccounts: append(d.Connections["custom"].CustomAccounts, CustomAccount{})}
		d.Connections["custom"].CustomAccounts[0].Name = fmt.Sprint(left)
		remaining := left
		d.recordQuota("account", []Quota{{Label: "7d", Remaining: &remaining}}, at)
		left--
		return nil
	}
	if err := store.change(change); err != nil {
		t.Fatal(err)
	}
	before := store.read()
	saved, _ := json.Marshal(before)
	if err := store.change(change); err != nil {
		t.Fatal(err)
	}
	if after, _ := json.Marshal(before); string(after) != string(saved) {
		t.Fatalf("a later change edited a state already read:\n%s\n%s", saved, after)
	}

	current, _ := json.Marshal(store.read())
	store.dir = filepath.Join(store.dir, "missing")
	if store.change(func(d *diskState) error { d.Usage["new"] = 1; return change(d) }) == nil {
		t.Fatal("saving to a missing directory succeeded")
	}
	if after, _ := json.Marshal(store.read()); string(after) != string(current) {
		t.Fatalf("a failed save changed the state:\n%s\n%s", current, after)
	}
}
