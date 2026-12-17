# confirm — Synchronous, fail-closed human confirmation plugin

[简体中文](README.zh-CN.md) | English

Before a `tools/call` whose labels match the `[confirm]` selector runs, the plugin **blocks synchronously** and sends the requester a Feishu interactive card. The call proceeds only after the requester approves. Rejection, timeout, or any error means the tool does not run. Only the card callback decides; model-supplied arguments cannot bypass it.

## Placement

- Install order is `audit → confirm → spill`: confirm goes before spill (outer to it). See the [plugin development guide](../../docs/plugin-development.md) for the general Registry, install lifecycle, and ordering contract.
- It only gates calls that token-authz already allowed and that match its selector. A `deny` stays a hard deny. `tools/list` is unaffected.
- Rejected calls are returned under plugin name `confirm` and recorded by the outermost audit plugin.

## Configuration

```toml
[confirm]
confirm              = ["risk=high"]          # label selectors needing confirmation; any match blocks; must not be empty
app_id               = "cli_xxx"              # Feishu app ID
app_secret_env       = "FEISHU_APP_SECRET"    # env var NAME holding the app secret
card_encrypt_key_env = "FEISHU_CARD_KEY"      # env var NAME holding the card callback Encrypt Key
identity_type        = "open_id"              # open_id (default) | user_id | union_id
timeout              = "300s"                 # how long to wait; default 300s
allow_requesters_env = "CONFIRM_ALLOW_REQUESTERS" # optional: env var NAME holding the requester allowlist
```

### Fields

- `confirm`: selector list, same syntax as other plugins. An empty list, a blank entry, or a syntax error fails startup (a plugin that gates nothing is a mistake).
- `app_id`: Feishu app ID.
- `app_secret_env` / `card_encrypt_key_env`: give the **environment variable names** only; secrets stay out of the config file. A missing name, or an unset/empty variable, fails startup.
- `identity_type` (default `open_id`): recipient ID type; one of `open_id`, `user_id`, `union_id`.
- `timeout` (default `300s`): duration string, must be greater than 0.
- `allow_requesters_env` (optional): the **environment variable name** holding the requester allowlist. Its value is a comma-separated list of business requester IDs (`Subject.ID`), e.g. `ou_aaa,ou_bbb`. Each entry is trimmed, empty entries are skipped, matching is case-sensitive.
  - Not set (or set to an empty string): no allowlist; behavior is unchanged.
  - Set, but the variable is not defined: startup fails, so a misspelled name cannot silently disable the allowlist.
  - Variable defined but empty: the allowlist is empty, every call that would get a card is rejected, and a Warn is logged at startup.
  - It applies only to calls that would get a card (a confirm rule matched, or `on_error = confirm`): a requester outside the list is rejected without a card, and the audit event has `enforced_by = allowlist`. `deny` rules and calls that match no rule are unaffected. Requesters on the list still have to approve the card themselves.
  - When the value comes from a ConfigMap, restart the Pod after changing it; environment variables are read only at process start.

Any invalid value fails startup; defaults are never applied silently.

### Callback forwarding (`[[confirm.forward]]`)

Several services can share one Feishu card callback URL. The button `value.ns` decides who handles a callback: if it matches a `[[confirm.forward]]` entry (and differs from this plugin's own `ns`), the callback is forwarded; otherwise it is decided locally. Only callbacks that passed signature verification and decryption are ever forwarded; unauthenticated or undecryptable ones are rejected first.

```toml
[[confirm.forward]]
ns = "vecli"
upstream = "http://127.0.0.1:8888/vecli/feishu/callback"   # mode defaults to raw

[[confirm.forward]]
ns = "dsh"
upstream = "http://agent-runtime.ai-ops.svc.cluster.local:3090/feishu/card-callback"
mode = "plaintext"
```

- `ns`: the namespace in the button `value.ns`. Must be unique and different from this plugin's own `ns`.
- `upstream`: full `http(s)` URL including the path.
- `mode` (default `raw`):
  - `raw`: reverse-proxies the original encrypted body and the `X-Lark-*` signature headers unchanged. The receiver must hold the same encrypt key and verify again. On failure it returns 502.
  - `plaintext`: forwards the decrypted, **unsigned** JSON, without `X-Lark-*` headers and with `X-Confirm-Forwarded: 1`. Timeout is 2.5 s, redirects are not followed. On failure (unreachable, timeout, non-2xx) it returns 200 with an error toast (`操作未送达，请稍后重试`) and the card stays as is. Use it only for internal services reached over a trusted network path that do low-risk operations only, because the receiver cannot verify who sent the request.
- Forwarded requests carry `X-Confirm-Forwarded: 1`; a callback that already has it is never forwarded again, which prevents loops.

## What deployers must know

1. **Fail closed**: timeout, any error (card send failure, signature failure, etc.), or an empty requester identity all result in **rejection**. The tool does not run.
2. **`identity_type = user_id` requires the Feishu app to have the user_id permission.** Otherwise the operator ID in the callback is empty and every confirmation is rejected. `open_id` needs no extra permission.
3. **A process restart loses in-flight approvals**: pending requests end rejected and the caller must retry.
4. **"Reads pass, writes only for the allowlist" on one tool**: register a projector that turns arguments into facts (e.g. `k8s.op`), write a rule that sends only writes to confirm (e.g. `when = "k8s.op in (create,update,delete)"`), and set `allow_requesters_env`. Reads match no rule and pass; writes reach a card only for requesters on the list.

## Audit fields

Every confirmation decision (approved, rejected on the card, timeout, `deny` rule, `on_error`, allowlist denial, missing identity) is written into `Call.Meta`, and an outer audit plugin records it in `Event.Meta`. Calls that match no rule and pass through write nothing. Empty fields are not written (e.g. a `deny` rule has no `confirm.operator` or `confirm.token`).

| Key | Content |
|-----|---------|
| `confirm.decision` | `approved` / `rejected` / `timeout` / `denied` |
| `confirm.enforced_by` | `config:rule[N]`, `config:selector "…"`, `on_error`, `allowlist` |
| `confirm.rule` | the matched rule expression |
| `confirm.reason` / `confirm.title` | match reason, rendered card title |
| `confirm.operator` | who acted on the card |
| `confirm.token` / `confirm.replica` | confirmation token and handling replica, for reconciling with Feishu callbacks |

- audit must be installed before confirm (outer to it) to see these keys.
- audit caps each value at 256 bytes; long reasons or titles get truncated.
- confirm still writes its own JSON audit log line (`[mcp] confirm: {...}`), so deployments without audit keep a record.
- Go code can read them via exported constants, e.g. `confirm.MetaDecision`.

When the client sends a call purpose in `_meta.purpose`, the card shows an extra `plain_text` row "调用目的（模型自述）" before the parameters (at most 300 bytes, round-tripped in the button value so the decided card keeps it), the JSON audit line has a `purpose` field, and audit records it as `Event.Purpose`. The model writes it; it is context for the approver only.

## Deployment prerequisites

- **Configure the card callback as plaintext + signature.** Do not enable body encryption in the Feishu console. `card_encrypt_key_env` is used only for signature verification.
- **Callback URL**: register `<public-base>/<mount-prefix>/plugin/confirm/callback` in the Feishu admin console, e.g. `/mcp/plugin/confirm/callback`. The route is public and protected by signature verification.
- **The requester identity must come from a trusted identity channel** (a header or request `_meta`) and, unless `recipient_meta_key` is set, match `identity_type`, so that `Subject.ID` is populated. Without an identity no card can be sent and the call is rejected.

Set `recipient_meta_key = "feishu_{identity_type}"` to send and verify cards using a separate identity (e.g. `feishu_open_id`). The gateway must overwrite both IDs. The same trusted token must supply the business principal through request metadata. Missing recipient metadata denies the confirmation; the allowlist and audit still use `Subject.ID`.
