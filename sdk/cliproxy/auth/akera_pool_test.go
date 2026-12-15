package auth

import (
	"encoding/json"
	ex "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	tr "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAkeraGate(t *testing.T) {
	t.Setenv("AKERA_POOL_STATE", t.TempDir())
	for _, tc := range []struct {
		src             tr.Format
		model, provider string
		ok              bool
	}{
		{tr.FormatClaude, "claude-opus-5-5", "claude", true},
		{tr.FormatClaude, "gpt-6.3-astra", "codex", false},
		{tr.FormatOpenAIResponse, "claude-opus-5-5", "claude", false},
		{tr.FormatOpenAIResponse, "gpt-6.3-astra", "codex", true},
		{tr.FormatOpenAI, "auto", "codex", false},
		{tr.FormatOpenAI, "gpt-other", "codex", false},
		{tr.FormatCodex, "gpt-6.3-astra", "claude", false},
	} {
		r := ex.Request{Model: tc.model}
		o := ex.Options{SourceFormat: tc.src}
		if (akeraGate([]string{tc.provider}, r, o) == nil) != tc.ok {
			t.Fatal(tc)
		}
		if akeraGate([]string{"claude", "codex"}, r, o) == nil {
			t.Fatal("mixed providers accepted")
		}
		o.OriginalRequest = []byte(`{"model":"auto"}`)
		if akeraGate([]string{tc.provider}, r, o) == nil {
			t.Fatal("alias accepted")
		}
	}
}
func TestAkeraLedger(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AKERA_POOL_STATE", dir)
	a := &Auth{ID: "first", Provider: "claude"}
	b := &Auth{ID: "second", Provider: "claude"}
	c := &Auth{ID: "third", Provider: "claude"}
	d := &Auth{ID: "other", Provider: "codex"}
	pool := []*Auth{d, a, b, c}
	now := time.Now()
	pick := func(id string, as []*Auth, want *Auth) {
		t.Helper()
		got, err := akeraPick(dir, id, "claude-opus-5-5", "scope", as, now)
		if want == nil {
			if err == nil || got != nil {
				t.Fatal("expected blocked")
			}
			return
		}
		if got != want || err != nil {
			t.Fatalf("session %s got %v, %v", id, got, err)
		}
	}
	for i := 0; i < 5; i++ {
		pick("thread1", pool, a)
	}
	pick("thread2", pool, b)
	pick("thread3", pool, c)
	pick("thread1", []*Auth{b, c, d}, nil)
	stamp := map[string]int64{akeraHash(a.ID): now.Add(time.Hour).Unix()}
	save := func() {
		v, _ := json.Marshal(stamp)
		if err := os.WriteFile(filepath.Join(dir, "limits.json"), v, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save()
	pick("thread1", pool, b)
	now = now.Add(2 * time.Hour)
	pick("thread1", pool, b)
	akeraQuotaRelease(Result{AuthID: b.ID})
	now = time.Now()
	pick("thread1", pool, c)
	stamp[akeraHash(c.ID)] = now.Add(time.Hour).Unix()
	save()
	pick("thread4", pool, nil)
	pick("thread4", []*Auth{d}, nil)
}
