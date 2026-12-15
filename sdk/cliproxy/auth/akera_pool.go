package auth

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/MoeForge/moego/ojson"
	ex "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Explicit protocol and model gates apply before any credential can be looked up.
func akeraGate(providers []string, req ex.Request, opts ex.Options) *Error {
	if os.Getenv("AKERA_POOL_STATE") == "" {
		return nil
	}
	src := opts.SourceFormat.String()
	model := req.Model
	orig := ojson.GetBytesNoCopy(opts.OriginalRequest, "model").String()
	if orig != "" && orig != model {
		return &Error{Code: "model_mapping_disabled", Message: "Model remapping is disabled", HTTPStatus: 400}
	}
	if len(providers) == 1 {
		switch src {
		case "claude":
			if providers[0] == "claude" && strings.HasPrefix(model, "claude-") && !strings.Contains(model, "/") {
				return nil
			}
		case "openai", "openai-response", "codex":
			if providers[0] == "codex" && model == "gpt-6.3-astra" {
				return nil
			}
		}
	}
	return &Error{Code: "provider_boundary", Message: "Request format, model and provider must match", HTTPStatus: 400}
}

var akeraLock sync.Mutex

type akeraLedger struct {
	Pins     map[string]string
	Cooldown map[string]int64
}

func akeraHash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func akeraRead(path string, v any) error {
	data, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	return json.Unmarshal(data, v)
}
func akeraSave(dir string, state akeraLedger) error {
	f, e := os.CreateTemp(dir, ".pins-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(state)
	if e == nil {
		e = f.Sync()
	}
	c := f.Close()
	if e != nil {
		return e
	}
	if c != nil {
		return c
	}
	return os.Rename(f.Name(), filepath.Join(dir, "pins.json"))
}
func akeraReadState(dir string) (akeraLedger, error) {
	s := akeraLedger{Pins: map[string]string{}, Cooldown: map[string]int64{}}
	err := akeraRead(filepath.Join(dir, "pins.json"), &s)
	if s.Pins == nil || s.Cooldown == nil {
		return s, fmt.Errorf("invalid affinity state")
	}
	return s, err
}
func akeraQuotaRelease(res Result) {
	dir := os.Getenv("AKERA_POOL_STATE")
	if dir == "" || res.AuthID == "" {
		return
	}
	akeraLock.Lock()
	defer akeraLock.Unlock()
	s, err := akeraReadState(dir)
	if err != nil {
		return
	}
	a := akeraHash(res.AuthID)
	for k, v := range s.Pins {
		if v == a {
			delete(s.Pins, k)
		}
	}
	wait := time.Minute
	if res.RetryAfter != nil && *res.RetryAfter > 0 {
		wait = *res.RetryAfter
	}
	until := time.Now().Add(wait).Unix()
	if until > s.Cooldown[a] {
		s.Cooldown[a] = until
	}
	if err = akeraSave(dir, s); err != nil {
		selectorLogEntry(nil).Error("failed to persist quota cooldown")
	}
}

// Count distinct conversations, never requests. Bind by protocol rather than
// model, so switching between Claude models does not rotate the account.
func akeraPick(dir, session, model, scope string, available []*Auth, now time.Time) (*Auth, error) {
	akeraLock.Lock()
	defer akeraLock.Unlock()
	fail := &Error{Code: "affinity_store_error", HTTPStatus: 503, Message: "Cannot read or persist account affinity"}
	s, err := akeraReadState(dir)
	if err != nil {
		return nil, fail
	}
	hold := map[string]int64{}
	if akeraRead(filepath.Join(dir, "limits.json"), &hold) != nil {
		return nil, fail
	}
	family := "claude"
	if model == "gpt-6.3-astra" {
		family = "codex"
	}
	key := akeraHash(family + "\x00" + scope + "\x00" + session)
	prior := s.Pins[key]
	capped := func(a string) bool { return s.Cooldown[a] > now.Unix() || hold[a] > now.Unix() }
	counts := map[string]int{}
	for _, a := range s.Pins {
		counts[a]++
	}
	var best *Auth

	for _, a := range available {
		if a == nil || a.Provider != family {
			continue
		}
		id := akeraHash(a.ID)
		if capped(id) {
			continue
		}
		if id == prior {
			return a, nil
		}
		if best == nil || authPriority(a) > authPriority(best) || (authPriority(a) == authPriority(best) && counts[id] < counts[akeraHash(best.ID)]) {
			best = a
		}
	}
	if prior != "" && !capped(prior) {
		return nil, &Error{Code: "session_auth_retry", HTTPStatus: 503, Message: "Bound account unavailable. Retry with the same account."}
	}
	if best == nil {
		return nil, &Error{Code: "provider_quota_exhausted", HTTPStatus: 429, Message: "No eligible " + family + " account remaining"}
	}
	s.Pins[key] = akeraHash(best.ID)
	if akeraSave(dir, s) != nil {
		return nil, fail
	}
	return best, nil
}
