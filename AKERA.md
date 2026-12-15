# Akera VM runbook

This fork runs as the login user's `akera-cliproxyapi.service`. T3 connects to two local providers. The proxy owns the OAuth logins. A deployment replaces the server binary and leaves the VM's credentials, settings, wrappers and session state in place.

## Service layout

Run these commands as the service owner on the VM.

```sh
export P="$HOME/.local/share/akera-cliproxyapi"
systemctl --user is-active akera-cliproxyapi.service
systemctl --user is-enabled akera-cliproxyapi.service
tailscale serve status
```

The user unit lives in `~/.config/systemd/user/akera-cliproxyapi.service`. These settings activate the fork's routing rules and native Claude forwarding. A stock binary or a service missing the environment variables can behave differently even with the same YAML.

```ini
[Service]
WorkingDirectory=%h/.local/share/akera-cliproxyapi
Environment=AKERA_STRICT_QUOTA_AFFINITY=1
Environment=AKERA_POOL_STATE=%h/.local/share/akera-cliproxyapi/pool-state
Environment=MANAGEMENT_STATIC_PATH=%h/.local/share/akera-cliproxyapi/static/management.html
ExecStart=%h/.local/share/akera-cliproxyapi/bin/cliproxyapi -config %h/.local/share/akera-cliproxyapi/config.yaml
Restart=on-failure
RestartSec=3
UMask=0077
```

Keep `$P` private (0700) and credential files at 0600. Keep `config.yaml`, `auth/`, `pool-state/`, `t3-api-key`, provider homes, logs and backups outside Git. Error logs can contain complete requests. For a host migration, restore the private VM assets and the user unit from a protected backup. A clone alone contains no logins or rollback scripts.

## Routing

Selected settings from `$P/config.yaml` follow. This is a redacted excerpt. Preserve the existing management secret, API keys, auth directory and local model catalogs.

```yaml
config-version: 8
server:
  host: 127.0.0.1
  port: 8317
management:
  allow-remote: true
  disable-control-panel: false
  disable-auto-update-panel: false
routing:
  strategy: fill-first
  session-affinity: true
  session-affinity-ttl: 168h
  session-affinity-subagents: true
  session-affinity-rebind-on: quota
  retry:
    request-retry: 0
    max-retry-credentials: 0
    max-retry-interval: 0
  cooldown:
    save-cooldown-status: true
quota-exceeded:
  switch-project: false
  switch-preview-model: false
upstream:
  claude:
    disable-claude-cloak-mode: true
  codex:
    disable-codex-cloaking: true
```

- **Provider boundary.** The gate in [akera_pool.go](sdk/cliproxy/auth/akera_pool.go) checks the source protocol, model and provider before account selection. Claude requests require a Claude account and a `claude-*` model. OpenAI and Codex requests require Codex and exactly `gpt-6.3-astra`. Mixed providers, automatic model selection and remapping are rejected. An exhausted pool returns an error to T3.
- **New conversations.** Fill-first is the base policy. For explicit sessions, the fork spreads new conversations across eligible accounts by priority, then fewest saved session assignments. Ties keep candidate order. This counts assignments, not remaining tokens or weekly quota.
- **Returning conversations.** Keep the same session ID or prompt cache key. The fork stores hashed assignments by provider family, caller scope and session in `pool-state/pins.json`. These survive restarts independently of the built-in 168-hour affinity timer. Requests without an explicit ID use the built-in selector and lack this durable guarantee.
- **Limits.** An account-level 429 or insufficient credit releases its assignments. The proxy honors Retry-After when supplied and otherwise applies a one-minute local cooldown. It also checks `pool-state/limits.json` for holds until a Unix timestamp in seconds. The next eligible account stays pinned. A temporary failure on a pinned account without a quota signal returns an error and preserves the assignment.
- **Thinking and caching.** [Native Claude forwarding](internal/runtime/executor/akera_native_claude.go) uses the original body for streaming, regular messages and upstream token counts. It preserves supplied Anthropic-Beta and Anthropic-Version values, system text, cache controls and signed thinking blocks. Adding `thinking.block_binding` during replay caused HTTP 400 on turn two. Keep body rewriting rules off for this deployment. A change of account can still mean a cold cache.

## Remote management

Tailscale Serve terminates HTTPS on tailnet port 18317 and proxies to the loopback listener. Keep Funnel off and restrict access with tailnet policy. The management key and the inference key are separate. The management UI requires the existing 1Password item **CLIProxyAPI management key**. Keep the corresponding `management.secret-key` in the private config.

```sh
# Restore this mapping only if missing.
sudo tailscale serve --bg --https=18317 http://127.0.0.1:8317
tailscale serve status
```

Open `https://<VM-MagicDNS-name>:18317/management.html` on the tailnet. The API prefix is `/v8/management`. Use OAuth Login, choose Claude or Codex, and authorize in the account owner's browser. For a remote localhost redirect, paste the complete callback URL into the same pending dashboard login. Treat that URL as a secret. Check Auth Files for the new entry. Repeat for each account.

## T3 wiring

`~/.t3/userdata/settings.json` holds the instance definitions. Both launchers read the inference key from `$P/t3-api-key` at runtime. T3 has no cross-provider fallback.

| T3 instance and driver | Binary and home under $P | Connection |
| --- | --- | --- |
| Claude · `claudeAgent` | `bin/t3/claude`, `claude/` | The wrapper sets `CLAUDE_CONFIG_DIR`, `ANTHROPIC_BASE_URL=http://127.0.0.1:8317` and `ANTHROPIC_AUTH_TOKEN`. It clears `ANTHROPIC_API_KEY` and `CLAUDE_CODE_OAUTH_TOKEN`. The default model is `claude-opus-5-5`. |
| Codex · `codex` | `bin/t3/codex`, `codex/` | The wrapper sets `CODEX_HOME` and `AKERA_CLIPROXY_API_KEY`. In `codex/config.toml`, provider `akera-cliproxy` uses that environment key, base URL `http://127.0.0.1:8317/v1` and the Responses API. The only model is `gpt-6.3-astra`. |

## Rebuild and verify

Use the merged Akera branch. Drain active requests before restarting. Keep the working tree clean and check the commit before installing. The following commands preserve the last binary in a fresh private directory and print its path.

```sh
(
  set -eu
  umask 077
  P="$HOME/.local/share/akera-cliproxyapi"
  export PATH="$P/toolchain/go/bin:$PATH" GOCACHE="$P/build-cache"
  cd "$P/source"
  test -z "$(git status --porcelain)"
  git switch main
  git pull --ff-only origin main
  git log -1 --oneline
  go test -trimpath ./internal/runtime/executor ./sdk/cliproxy/auth -run '^(TestAkera|TestClaudeExecutor_)' -count=1
  b=$(mktemp -d "$P/backup/redeploy-XXXXXXXX")
  cp -p "$P/bin/cliproxyapi" "$b/cliproxyapi"
  echo "$b"
  go build -trimpath -ldflags="-s -w" -o "$P/bin/cliproxyapi.next" ./cmd/server
  chmod 700 "$P/bin/cliproxyapi.next"
  mv "$P/bin/cliproxyapi.next" "$P/bin/cliproxyapi"
  systemctl --user restart akera-cliproxyapi.service
  systemctl --user is-active akera-cliproxyapi.service
)
```

Verify the dashboard on the tailnet. In T3 send two turns in the same high-effort Opus conversation that produces signed thinking on the first turn. Confirm turn two succeeds, the same Claude account handles both, and Codex usage stays unchanged. Check cache reads with a sufficiently long repeated prefix. The automated tests cover exact request bytes, headers, provider isolation, spread and quota release.

## Rollback

**Undo a binary update.** Set `B` to the backup directory printed by the rebuild. This keeps the current pool, T3 configuration and logins. A binary older than the thinking fix can reintroduce the 400.

```sh
(
  set -eu
  P="$HOME/.local/share/akera-cliproxyapi"
  install -m 700 "${B:?Set B to the saved directory}/cliproxyapi" "$P/bin/cliproxyapi.previous"
  mv "$P/bin/cliproxyapi.previous" "$P/bin/cliproxyapi"
  systemctl --user restart akera-cliproxyapi.service
  systemctl --user is-active akera-cliproxyapi.service
)
```

**Return T3 to native providers on this VM.** Finish active work first and leave the T3 server available for routing updates. The VM's helper depends on the original private backup, T3 runtime and quota dashboard. Preserve them.

```sh
"$HOME/.local/share/akera-cliproxyapi/rollback"
```

The helper restores the native instance settings, migrates project, task and thread selections, restores the quota dashboard, removes the Serve mapping on 18317 and disables the proxy. It keeps OAuth files offline. Check for failed migrations in the helper output, verify native providers in T3 Settings → Providers, and confirm the service is inactive and the Serve mapping is gone.
