[简体中文](README.zh-CN.md) · [Plugin development](../../docs/plugin-development.md)

# MCP approval

Install the plugins you need in the order `audit → whitelist → confirm → spill`. Token admission runs first. The plugin gates tool execution and leaves `tools/list` unchanged.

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

Approval requires a trusted requester identity. The optional `allow_requesters_env` names a comma-separated list of business identities. An unset variable prevents startup. An empty list denies all calls requiring approval. Listed users still need to confirm each operation.

## Client contract

Use stateful Streamable HTTP with MCP 2025-11-25, preserve SSE and `Mcp-Session-Id`, and advertise `elicitation.form`. Only trusted clients should hold the bearer. They must verify the human responding to each prompt. The server issues `elicitation/create` within the original tool call and requires exactly `{"action":"accept","content":{"approve":true}}`. Missing capabilities, invalid answers, cancellation, disconnection and timeouts block execution. Sessionless reads remain available. Configure owner routing or session affinity for replicas.

Direct calls include a projected summary or redacted arguments. Treat `_meta.purpose` as model-provided context. The plugin exposes no HTTP approval endpoint and requires no chat application credentials.

## Delegation and audit

Bind each delegated bearer to `issuer`, `agent_id`, `service`, `secret_env` and scopes in `[tokens.a2a]`. Use independent bearer and signing secrets of at least 32 bytes each. The server verifies the signed identity, audience, expiry and argument digest in `_meta["infra.example.com/confirm"].context`. Delegated writes require approval even without a matching selector. The Agent displays the bound arguments, checks permissions and consumes the decision before returning it. Set `infra_only = true` to require signed calls. A legacy `url` is accepted for configuration compatibility only.

The audit event records the decision, parameter digest, execution result and replica. The outer audit plugin can read `confirm.decision`, `confirm.enforced_by`, `confirm.rule`, `confirm.reason`, `confirm.title`, `confirm.operator` and `confirm.replica`. For delegated calls `confirm.token` contains the operation ID.

Use `InstallWithGrant(r, func(id, tool string) bool { ... })` to supplement the global identity list for a resolved tool name. Use the same callback for whitelist and confirm. It never replaces token checks, a required identity, deny rules or approval. An empty global list still permits explicit grants. Keep the callback safe for concurrent calls.
