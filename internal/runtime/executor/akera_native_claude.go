package executor

import (
	"bytes"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	ex "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	tr "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	"net/http"
	"os"
	"strings"
)

// Keep the native payload independent of all translator scratch buffers. The
// signature on a replayed thinking block belongs to the original input bytes.
func akeraClaudeWireBody(req ex.Request, opts ex.Options) []byte {
	if opts.SourceFormat != tr.FormatClaude || os.Getenv("AKERA_POOL_STATE") == "" {
		return nil
	}
	if len(opts.OriginalRequest) > 0 {
		return bytes.Clone(opts.OriginalRequest)
	}
	return bytes.Clone(req.Payload)
}

func akeraClaudeWireHeaders(dst, src http.Header) {
	for _, name := range []string{"Anthropic-Beta", "Anthropic-Version"} {
		if values := helps.HeaderValuesCaseInsensitive(src, name); len(values) > 0 {
			for key := range dst {
				if strings.EqualFold(key, name) {
					delete(dst, key)
				}
			}
			dst[name] = append([]string(nil), values...)
		}
	}
}
