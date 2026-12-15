package executor

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	auth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	ex "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	tr "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestAkeraNativeSignedThinkingReplay(t *testing.T) {
	t.Setenv("AKERA_POOL_STATE", t.TempDir())
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			payload := []byte(fmt.Sprintf(`{ "model": "claude-opus-5-5", "stream": %t, "max_tokens": 64,
 "system":[{"type":"text","text":"prefix","cache_control":{"type":"ephemeral"}}],
 "thinking":{"type":"adaptive","display":"summarized"},
 "messages":[{"role":"user","content":"one"},{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"fixture-only"},{"type":"text","text":"OK"}]},{"role":"user","content":"two"}] }`, stream))
			const beta = "prompt-caching-2024-07-31,oauth-2025-04-20"
			const version = "2023-06-01"
			seen := make(chan bool, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got, _ := io.ReadAll(r.Body)
				seen <- bytes.Equal(got, payload) && r.Header.Get("Anthropic-Beta") == beta && r.Header.Get("Anthropic-Version") == version
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
				} else {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"type":"message","role":"assistant","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn"}`)
				}
			}))
			defer server.Close()
			a := &auth.Auth{Provider: "claude", Attributes: map[string]string{"api_key": "test-only", "base_url": server.URL}}
			in := ex.Request{Model: "claude-opus-5-5", Payload: bytes.Clone(payload)}
			opts := ex.Options{SourceFormat: tr.FormatClaude, OriginalRequest: bytes.Clone(payload), Headers: http.Header{"Anthropic-Beta": {beta}, "Anthropic-Version": {version}}}
			e := NewClaudeExecutor(&config.Config{})
			if stream {
				out, err := e.ExecuteStream(context.Background(), a, in, opts)
				if err != nil {
					t.Fatal(err)
				}
				for c := range out.Chunks {
					if c.Err != nil {
						t.Fatal(c.Err)
					}
				}
			} else if _, err := e.Execute(context.Background(), a, in, opts); err != nil {
				t.Fatal(err)
			}
			select {
			case ok := <-seen:
				if !ok {
					t.Fatal("native body or beta/version headers changed")
				}
			default:
				t.Fatal("no upstream request")
			}
		})
	}
}
