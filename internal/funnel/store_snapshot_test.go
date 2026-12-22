package funnel

import (
	"crypto/cipher"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type pausedSeal struct {
	cipher.AEAD
	started, resume chan struct{}
}

func (p pausedSeal) Seal(dst, nonce, plaintext, ad []byte) []byte {
	close(p.started)
	<-p.resume
	return p.AEAD.Seal(dst, nonce, plaintext, ad)
}

func TestSnapshotDuringSave(t *testing.T) {
	s, err := NewStore(t.TempDir(), "snapshot-test-admin")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.change(func(d *diskState) error {
		d.Requests = []RequestLog{{ID: "old", Tokens: &Tokens{Total: 3}}}
		d.KeyDaily["a"] = DailyUsage{UsageTotals: UsageTotals{Confirmed: &UsageTotals{Requests: 5}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	gate := pausedSeal{s.cipher, make(chan struct{}), make(chan struct{})}
	s.cipher = gate
	done := make(chan error, 1)
	go func() {
		done <- s.change(func(d *diskState) error {
			d.Requests[0].Tokens.Total = 7
			d.KeyDaily["a"].Confirmed.Requests = 9
			d.Requests[0].Model = strings.Repeat("model", 10000)
			return nil
		})
	}()
	select {
	case <-gate.started:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("save stalled")
	}
	read := make(chan diskState, 1)
	go func() { read <- s.read() }()
	select {
	case prev := <-read:
		close(gate.resume)
		if prev.Requests[0].Tokens.Total != 3 || prev.KeyDaily["a"].Confirmed.Requests != 5 {
			t.Fatal("uncommitted state visible")
		}
	case <-time.After(time.Second):
		close(gate.resume)
		t.Fatal("read blocked behind persistence")
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(s.dir, "state.enc"))
	if err != nil || info.Size() > 10000 {
		t.Fatal("expected compressed state", err)
	}
	restored, err := NewStore(s.dir, s.Admin)
	if err != nil || restored.view().Requests[0].Tokens.Total != 7 {
		t.Fatal("restart lost update", err)
	}
	s.cipher = gate.AEAD
	s.dir = filepath.Join(s.dir, "missing")
	if err = s.change(func(d *diskState) error { d.Usage["bad"] = 1; return nil }); !errors.Is(err, os.ErrNotExist) || s.view().Usage["bad"] != 0 {
		t.Fatal("published failed write", err)
	}
}
