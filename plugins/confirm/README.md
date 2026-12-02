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
```

### Fields

- `confirm`: selector list, same syntax as other plugins. An empty list, a blank entry, or a syntax error fails startup (a plugin that gates nothing is a mistake).
- `app_id`: Feishu app ID.
- `app_secret_env` / `card_encrypt_key_env`: give the **environment variable names** only; secrets stay out of the config file. A missing name, or an unset/empty variable, fails startup.
- `identity_type` (default `open_id`): requester ID type; one of `open_id`, `user_id`, `union_id`.
- `timeout` (default `300s`): duration string, must be greater than 0.

Any invalid value fails startup; defaults are never applied silently.

## What deployers must know

1. **Fail closed**: timeout, any error (card send failure, signature failure, etc.), or an empty requester identity all result in **rejection**. The tool does not run.
2. **`identity_type = user_id` requires the Feishu app to have the user_id permission.** Otherwise the operator ID in the callback is empty and every confirmation is rejected. `open_id` needs no extra permission.
3. **A process restart loses in-flight approvals**: pending requests end rejected and the caller must retry.

## Deployment prerequisites

- **Configure the card callback as plaintext + signature.** Do not enable body encryption in the Feishu console. `card_encrypt_key_env` is used only for signature verification.
- **Callback URL**: register `<public-base>/<mount-prefix>/plugin/confirm/callback` in the Feishu admin console, e.g. `/mcp/plugin/confirm/callback`. The route is public and protected by signature verification.
- **The requester identity must come from a trusted identity channel** (a header or request `_meta`) and be an ID of the configured `identity_type`, so that `Subject.ID` is populated. Without an identity no card can be sent and the call is rejected.
