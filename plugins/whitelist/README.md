English | [简体中文](README.zh-CN.md)

[Back to root README](../../README.md) | [Plugin development](../../docs/plugin-development.md)

# whitelist — per-person allowlist plugin (synchronous, fail-closed)

For a `tools/call` whose tool labels match a `[whitelist].tools` selector, the call runs only when the
caller (`Subject.ID`) is on the list. Callers off the list, or with no identity, are denied and the
downstream tool is never called.

- Chain position: install order `audit → whitelist → confirm → spill`. whitelist only judges and has no
  side effects, so it sits before the waiting policy confirm: people off the list never get a
  confirmation card, people on the list still go through confirm. See the
  [plugin development documentation](../../docs/plugin-development.md) for the general contracts.
- It only gates calls already admitted by token authz that match its selectors; unmatched tools are
  allowed for everyone.
- `tools/list` is not filtered: the caller identity may come from the `tools/call` request `_meta`, so
  it cannot be judged per person at list time. People off the list can see controlled tools and are
  denied when they call them.

## Configuration

```toml
[whitelist]
tools     = ["risk=high", "pkg=billing"]   # controlled-tool selectors, OR'ed; must not be empty
users_env = "MCP_WHITELIST_USERS"          # name of the env var holding the list
```

The variable holds comma-separated caller IDs:

```text
MCP_WHITELIST_USERS=ou_aaa,ou_bbb,svc-robot
```

### Fields

- `tools`: selector list, same syntax as other plugins (`= != in(...) notin(...) key !key`, commas inside
  one selector are AND). An empty list, a blank entry, or a syntax error fails startup.
- `users_env`: the **variable name** only; the list stays out of the config file. A missing name, or an
  **unset** variable, fails startup.
  - Each entry is trimmed and compared to `Subject.ID` exactly (case-sensitive); empty entries are
    skipped and duplicates removed.
  - A variable **set to an empty string** means an empty list: controlled tools are denied for
    everyone, and a Warn is logged at startup.
  - Service accounts bound with `[[tokens]].identity = "fixed:<id>"` go on the list as `<id>`.

Any invalid field fails startup; nothing silently falls back to a default.

## Decisions

| Case | Outcome |
| --- | --- |
| Not `tools/call` | pass through |
| `tools/call` matching no selector | pass through |
| Matched, no caller identity | deny: `该工具仅限白名单用户调用，但无法确定调用人身份` |
| Matched, caller not on the list | deny: `该工具仅限白名单用户调用` |
| Matched, caller on the list | continue |

The caller sees the denial text prefixed with `permission denied: `.

## Audit fields

Denials are returned through `runtime.DenyResult` with `denied_by = whitelist` and `deny_reason` set to
the reason above; the audit plugin records them as `Event.DeniedBy` / `Event.DenyReason`. The following
keys are also written to `Call.Meta` and recorded by audit in `Event.Meta`. They are written only on
denial; allowed and unmatched calls write nothing.

| Key | Content |
|-----|---------|
| `whitelist.decision` | always `denied` |
| `whitelist.matched` | the first matching selector, verbatim (in `tools` order) |
| `whitelist.cause` | `no_identity` / `not_in_list` |

- audit must be installed before whitelist (outer) to see these keys.
- audit caps each value at 256 bytes, so a very long selector in `whitelist.matched` gets truncated.
- Go code can use the exported constants, e.g. `whitelist.MetaCause`.
- Nothing is logged per request; the startup log shows the selectors and the list size, never the list.

## Difference from confirm's `allow_requesters_env`

Both can be installed together and work independently:

- confirm's `allow_requesters_env` restricts who can request approval via MCP.
- whitelist selects tools with its own selectors, does not depend on confirm, and allows or denies by
  the list on every match.

## Deployment prerequisites

- **The caller identity must come from a trusted channel** (headers overwritten by a trusted gateway,
  request `_meta`, or a token's fixed identity) so that `Subject.ID` is set. Controlled calls without an
  identity are always denied.
- **Changing the list needs a restart**: the list is read once at startup. Env vars injected from a
  ConfigMap do not update while the Pod runs; roll the Pods after editing the ConfigMap.

Use `InstallWithGrant(r, func(id, tool string) bool { ... })` to supplement the global identity list for a resolved tool name. Use the same callback for whitelist and confirm. It never replaces token checks, a required identity, deny rules or approval. An empty global list still permits explicit grants. Keep the callback safe for concurrent calls.
