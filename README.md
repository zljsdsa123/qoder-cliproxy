# qoder-cliproxy

CPA native dynamic plugin prototype for **Qoder China (CN)**. It exposes Chat Completions, a static CN model list, account credential parsing, OAuth device login, device-token refresh, credit/quota tracking, and upstream error classification. International Qoder, check-in, and Qoder2API-Hub dashboard features are out of scope.

## Current status

This is an early implementation, **not yet validated against a live Qoder account**. The request body is a minimal adaptation of Qoder's `baseprompt.json` template and still requires upstream verification. Model names and limits are a local snapshot, not a live catalog. Device login reads the local Qoder CN machine_id file, or creates a persistent local ID when none exists; it does not impersonate another device.

## Quota and error classification

- **Allowance source**: `GET https://openapi.qoder.com.cn/api/v2/quota/usage` (the endpoint behind
  the official client's usage view), authenticated with the COSY security token as a bearer.
  Plan (`userQuota`), add-on (`addOnQuota`) and an available, capped organization pool
  (`orgResourcePackage`) are summed. An unlimited pool (`cap = -1`) and the
  "never expires" timestamp are ignored.
- **Quota provider**: `quota.describe` / `quota.fetch` are implemented, so the management panel can
  read the live balance. `quota.reset` is reported as unsupported (Qoder has no reset API).
- **Request gate**: a credential whose cached allowance is exhausted, or that is cooling down, is
  rejected with 429 so the host rotates accounts. Probe failures fail open — an unreachable billing
  endpoint never blocks traffic.
- **Business codes** (Qoder answers HTTP 200 and reports these inside the SSE stream):

  | code | meaning | result |
  |---|---|---|
  | `105` / HTTP 401 / bare 403 | session invalid | 401 (re-login) |
  | `110`,`112`–`119`,`122`,`6004`,402 | allowance exhausted | 429 + 30 min cooldown |
  | `10605` | model queued | retryable 429, no cooldown |
  | HTTP 429 | rate limited | retryable 429 + 1 h cooldown |

  The business code is matched first, so a `403` envelope wrapping `112` is treated as quota, and a
  queue message that merely mentions "credit exhausted" is not.

## Outbound proxy

Every outbound leg (inference, token refresh, login poll) follows the host's
proxy semantics instead of connecting directly:

- **Per-credential**: `proxy_url` at the top level of the auth JSON file, or the
  runtime value the host merges into credential metadata.
- **System proxy**: the global `proxy-url` the host advertises on Host-bearing
  requests (parse / login / refresh) is cached and used as a fallback, because
  executor calls carry no host summary.
- **Schemes**: `http`, `https`, `socks5`, `socks5h` (credentials may be embedded
  as `socks5://user:pass@host:1080`). `direct` / `none` bypass both the global
  and environment proxies. Transport comes from CPA's `sdk/proxyutil`, so the
  plugin behaves exactly like every other host egress path.
- **Precedence**: request metadata `proxy_url` -> credential file `proxy_url` ->
  cached system proxy -> inherit environment / direct.
- **Fail open**: an invalid or unsupported proxy logs a warning and falls back to
  the default transport rather than failing the request.

## Credential import

The parser accepts a flat JSON credential with `access_token` and `uid`; `machine_id`, `refresh_token`, `name`, organization fields, user type, optional machine headers, and `proxy_url` are retained when present. The OAuth login flow obtains tokens via Qoder CN device authorization and stores a local `machine_id`.

Protect the CPA auth directory as it contains bearer credentials. Do not share credentials or commit auth files.

## Executor behavior

- Upstream only accepts streaming, so every request is streamed and the
  non-streaming path folds the SSE stream back into one `chat.completion`.
- The folded response carries `content`, `reasoning_content`, `tool_calls`,
  `finish_reason` (defaults to `tool_calls` when only tool calls were produced)
  and `usage` when the upstream sends it.
- A stream with neither content nor tool calls is reported as an error instead
  of an empty success.
- Upstream error status carried inside an SSE frame (`statusCodeValue >= 400`) is
  surfaced as an upstream error so the host can cool the credential down.
- In-stream business errors (`{"error":{"code":112,...}}`) are classified: quota codes return 429
  and cool the credential, `105` returns 401.
- Request messages are normalized before they are sent: the OpenAI-only `developer` role becomes
  `system`, assistant `tool_calls` always carry `{id,type,function:{name,arguments}}` with arguments
  as a JSON string, tool results keep `tool_call_id`/`name`, and user `content` parts keep images.
  Assistant tool calls are folded into text when the request carries no `tools`.
- Chunk framing follows the inbound path: `/v1/chat/completions` and
  `/v1/completions` get bare JSON, cross-format callers get `data: ` framed
  chunks.

## Model aliases

Aliases are owned by the CPA host, not by this plugin. The host already applies its OAuth model
alias pipeline to plugin providers: the channel key is the plugin provider key (`qoder`), and the
credential is classified as OAuth because the auth metadata carries `access_token` / `refresh_token`.

Configure aliases globally in `config.yaml`:

```yaml
oauth:
  model-alias:
    qoder:
      - name: "qfmodel"          # upstream ID published by this plugin's static catalog
        alias: "qwen3.8-flash"   # client-visible ID
        display-name: "Qwen3.8 Flash"  # optional catalog label
        # fork: true             # also keep the original "qfmodel" visible
        force-mapping: true      # rewrite the response "model" field back to the alias
```

The upstream models are `qfmodel`, `dfmodel`, and `gfmodel` (see `internal/plugin/register.go`).
With `fork: false` (the default) the original ID is replaced in the listing; requests using the
alias are resolved back to the upstream ID before the plugin executor sees them.

Per-credential aliases can also live in the auth JSON file. They take precedence over the global
entry for the same client-visible alias:

```json
{
  "type": "qoder",
  "access_token": "...",
  "uid": "...",
  "model_aliases": [{"name": "qfmodel", "alias": "qw-flash"}]
}
```

Notes:

- `api-keys.*.models[]` aliases do not apply here; that path is for API-key upstreams only.
- The auth file `model_aliases` key reaches the running credential through the file watcher. When a
  credential is uploaded or reloaded through a plugin that claims the file (as this plugin does),
  check the credential details in the management UI before relying on that path; the global
  `oauth.model-alias.qoder` entry applies regardless of how the credential was imported.
- Alias names share one client-visible namespace across providers. Overlapping names across
  providers are ambiguous, so prefer unique aliases or per-credential `prefix`.
- The plugin itself stays a static catalog; adding a model still requires a plugin release, while
  aliases only require a config reload.

## Install into local CPA

```sh
chmod +x install.sh
./install.sh
```

The script builds the matching macOS `.dylib` or Linux `.so`, installs it to `~/.cli-proxy-api/plugins`, enables `qoder` under `plugins.configs`, and restarts the Homebrew CPA service on macOS when available. Override the paths with `CLIPROXY_PLUGIN_DIR` and `CLIPROXY_CONF`; override the target architecture with `PLUGIN_ARCH=arm64|amd64`.

## Build and test

```sh
go test -race ./...
go vet ./...
CGO_ENABLED=1 go build -buildmode=c-shared -o qoder.dylib .
```

The resulting dynamic library must match the CPA host OS and architecture. The plugin uses the CPA v8 plugin ABI (`CLIProxyAPI/v8` v8.0.78).

## CI and releases

- `.github/workflows/ci.yml` runs on every push to `main` and on pull requests: `gofmt` check, `go vet`,
  `go test -race`, and a `c-shared` build.
- `.github/workflows/release.yml` runs on `v*` tags and publishes five platform archives
  (darwin arm64/amd64, linux amd64/arm64, windows amd64) with SHA-256 files:

  ```sh
  git tag v0.1.0 && git push origin v0.1.0
  ```

## Scope and protocol references

Domestic inference endpoint: `gateway.qoder.com.cn`, `/algo/api/v2/service/pro/sse/agent_chat_generation`. The COSY request signature and Qoder custom body encoding are implemented in `internal/qoder/sign.go`; review compatibility and service terms before deployment. No account/device identity spoofing or rate-limit bypass behavior is included.
