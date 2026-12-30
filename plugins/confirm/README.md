[简体中文](README.zh-CN.md) · [Plugin development](../../docs/plugin-development.md)

# MCP approval

Install the plugins you need in the order `audit → whitelist → confirm → spill`. Token admission runs first. The plugin registers `request_authorization` for direct calls.

```toml
[confirm]
confirm = ["capability=write"]
allow_requesters_env = "MCP_ALLOWED_USERS"
timeout = "300s"
on_error = "confirm"

[[confirm.rule]]
when = "risk=forbidden"
action = "deny"
reason = "Unavailable in this environment"

[[confirm.rule]]
when = "risk=high"
action = "confirm"
reason = "High-risk operation"
title = '{{index . "name"}}'
```

The first matching explicit rule wins. An empty `when` matches everything. Each rule needs a reason and may provide a Go text template for its title. Shorthand selectors run last. Projection errors require approval by default. Set `on_error="deny"` to block them. Delegated calls always stop on projection errors.

Approval requires a trusted requester identity. The optional `allow_requesters_env` names a comma-separated list of business identities. An unset variable prevents startup. An empty list denies all calls requiring approval.

## Temporary approval

When the user explicitly requests autonomous execution, call `request_authorization` before the task. Supply local names and purposes together.

```json
{"scope":"tools","tools":[{"name":"scale","purpose":"Set replicas"},{"name":"notify","purpose":"Notify the owner"}]}
```

Use `{"scope":"global"}` for all current and future tools on this server or `{"scope":"revoke"}` to revoke. Each change requires a fresh MCP form response. The user enters a positive integer in `authorization_hours`. The Feishu client offers 1h, 6h, 12h, 24h, 3d, 7d and custom hours. The maximum is one calendar month from confirmation, capped at the last day of the next month in Beijing time. Global requests remind users that individual tools can be authorized instead. Each new grant replaces the previous scope. Use never extends expiry.

The token name and verified requester ID bind the grant across sessions. A grant includes all arguments, writes and members of any selected compact entry. Token checks, allowlists and deny rules still apply. Reused approvals set `confirm.enforced_by=authorization`. Delegations and projection errors always follow the original policy. The tool is absent in `infra_only` mode.

Storage defaults to process memory. For persistence across restarts or replicas, set `authorization_dir` under `[confirm]` to a private directory shared only by this service. Create it first with mode `0700` and use the same OS user and a filesystem supporting atomic rename. Read errors fall back to per-call approval. Expired files have no effect and are replaced or removed on the next grant or revocation.

To use Redis, set `MCP_AUTHORIZATION_REDIS_ADDR` and a service-specific `MCP_AUTHORIZATION_REDIS_PREFIX` on all replicas. Set `MCP_AUTHORIZATION_REDIS_USERNAME` and `MCP_AUTHORIZATION_REDIS_PASSWORD` for authentication. Use a trusted Redis instance with restricted access to these keys. Redis and `authorization_dir` are mutually exclusive. Redis stores grants with a fixed TTL. Read failures restore per-call approval and write failures return an error.

## Client contract

Use stateful Streamable HTTP with MCP 2025-11-25, preserve SSE and `Mcp-Session-Id`, and advertise `elicitation.form`. Only trusted clients should hold the bearer. They must verify the human responding to each prompt. The server issues `elicitation/create` within the original tool call and requires exactly `{"action":"accept","content":{"approve":true}}`. Missing capabilities, invalid answers, cancellation, disconnection and timeouts block execution. Sessionless reads remain available. Configure owner routing or session affinity for replicas.

Direct calls include a projected summary or redacted arguments. Treat `_meta.purpose` as model-provided context. The plugin exposes no HTTP approval endpoint and requires no chat application credentials.

## Delegation and audit

Bind each delegated bearer to `issuer`, `agent_id`, `service`, `secret_env` and scopes in `[tokens.a2a]`. Use independent bearer and signing secrets of at least 32 bytes each. The server verifies the signed identity, audience, expiry and argument digest in `_meta["infra.example.com/confirm"].context`. Delegated writes require approval even without a matching selector. The Agent displays the bound arguments, checks permissions and consumes the decision before returning it. Set `infra_only = true` to require signed calls. A legacy `url` is accepted for configuration compatibility only.

The audit event records the decision, parameter digest, execution result and replica. The outer audit plugin can read `confirm.decision`, `confirm.enforced_by`, `confirm.rule`, `confirm.reason`, `confirm.title`, `confirm.operator` and `confirm.replica`. For delegated calls `confirm.token` contains the operation ID.

Use `InstallWithGrant(r, func(id, tool string) bool { ... })` to supplement the global identity list for a resolved tool name. Use the same callback for whitelist and confirm. It never replaces token checks, a required identity, deny rules or approval. An empty global list still permits explicit grants. Keep the callback safe for concurrent calls.
