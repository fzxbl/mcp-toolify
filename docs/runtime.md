# Runtime

English | [简体中文](runtime.zh-CN.md)

Return to the [root README](../README.md).

The runtime package provides `Registry`, the HTTP MCP handler, token authentication, label admission, W3C trace context, plugin middleware, and plugin HTTP routes. After plugins are installed, the base performs configuration and registration checks before accepting requests.

## Configuration

`toolify.Config` is an alias of `runtime.Config`:

| Field | Semantics |
| --- | --- |
| `Addr` | HTTP listen address, such as `:8080`; empty means listen on a system-assigned port. |
| `SelfAddr` | This replica's **directly dialable** `host:port`, such as `10.1.2.3:8011`. It is the replica identity (ID ownership and peer dialing), so it must not be a load-balancer address. When empty, standalone startup falls back to the actual listen address. |
| `PublicBaseURL` | The **outward** entry address, such as `https://mcp.example.com`, used only by `PublicURL` to build absolute links; a domain or VIP is fine. Derived as `http://<SelfAddr>` when empty. |
| `ConfigPath` | Path to the base TOML containing at least one `[[tokens]]`. Empty, unreadable, or tokenless configuration fails startup. |
| `Enable` | Package-name allowlist applied during registration; empty means no filtering. |
| `Match` | Label selector applied during registration; empty or all-whitespace means no filtering, while syntax errors fail startup. |
| `RequiredPlugins` | Plugin names that must be installed; unioned with top-level `required_plugins` from the configuration file. Missing plugins fail startup. |
| `Peers` | Static `host:port` allowlist of sibling replicas; `SetPeerProvider` may provide it dynamically, and the later setter replaces the earlier one. |
| `Logger` | Receives every operational log line from the base and plugins, with a level, plus a `logid` field on request-path lines. Any `*slog.Logger` works as-is; other loggers implement the single `Log` method. `nil` forwards to `slog.Default()` (the standard `log` package unless the host changed it). See [Logging](#logging). |

`ConfigPath` and at least one token are startup prerequisites; the runtime has no configuration switch for disabling token authentication. See [`config.example.toml`](../config.example.toml) for a complete field example.

### Logging

The base and the bundled plugins write no line through the standard `log` package directly; everything goes through `runtime.Logger`:

```go
type Logger interface {
	Log(ctx context.Context, level slog.Level, msg string, args ...any)
}
```

The signature matches `(*slog.Logger).Log`, so a `*slog.Logger` can be passed directly; zap, zerolog and logrus can be wrapped with their slog handlers via `slog.New(h)`. Any other logger implements this one method, for example GoFrame's glog:

```go
type glogAdapter struct{ l *glog.Logger }

func (a glogAdapter) Log(ctx context.Context, lvl slog.Level, msg string, args ...any) {
	v := append([]any{msg}, args...)
	switch {
	case lvl >= slog.LevelError:
		a.l.Error(ctx, v...)
	case lvl >= slog.LevelWarn:
		a.l.Warning(ctx, v...)
	case lvl >= slog.LevelInfo:
		a.l.Info(ctx, v...)
	default:
		a.l.Debug(ctx, v...)
	}
}

r := toolify.New(toolify.Config{ConfigPath: "mcp.toml", Logger: glogAdapter{g.Log()}}, tools.RegisterAll)
```

Contract: `msg` is a complete, human-readable sentence; `args` are slog-style key/value pairs and currently carry only `logid` (the join key with access logs and audit events). Levels: `Info` for startup summaries and housekeeping, `Warn` for admission denials, `tools/list` filtering and risky configuration, `Error` for lost audit events, spill write failures and panics, `Debug` for per-request diagnostics. Plugins obtain the same logger via `Registry.Logger()`.

### Process-wide state

The following state is shared by the process rather than isolated per `Registry`: the mount prefix (given by `Mount`), owner-routed tool declarations, owner-routed path declarations, the peer allowlist/provider, and the logger (`Config.Logger`, set when the `Registry` is constructed). A process should assemble one mutually compatible configuration; use separate processes when different prefixes, owner declarations, or peer sets are needed. Call `Config.Peers`, `SetPeerProvider`, and owner-route registration before traffic begins.

### Base TOML sections

Top-level keys include `identity_headers`, `trust_identity_header`, `required_plugins`, and `[[tokens]]`. After decoding the base, the runtime checks that every configuration item is claimed: unknown keys, misspelled sections or fields, and plugin sections without a corresponding installed plugin all fail startup. Plugins should decode their sections through `Registry.Config` into named structs; falling back to a map weakens spelling checks.

* `identity_headers` is an ordered list of request headers; the first non-empty value wins. When omitted or empty, it defaults to `["X-MCP-User"]`. It is read only when `trust_identity_header = true`.
* `trust_identity_header` defaults to `false`. Enable it only when a trusted gateway has authenticated the caller and overwrites these headers; the base does not implement per-person authorization based on them.
* `required_plugins` is an array of plugin names and is merged with `Config.RequiredPlugins`.
* For each `[[tokens]]`, `token`, `name`, and `applicant` must be non-empty; `token` and `name` must be unique. Instead of `token`, an entry may set `token_env = "<ENV_VAR>"` to read the token value from that environment variable (set exactly one of the two; an unset or empty variable fails startup), so the file holds no secrets and can live in a ConfigMap or in version control. `allow` and `deny` are selector-string arrays, with OR semantics within each array.
* `identity` is optional and accepts only `fixed:<non-empty id>`. Once bound, request identity headers are never read for that token, even when `trust_identity_header` is enabled; without a fixed identity and without trusted headers, `Subject.ID` is empty.

Send `Authorization: Bearer <token>` on each request. Only standalone MCP calls also accept a bare token. An unconfigured or unrecognized token returns HTTP 401, and errors never echo the token. `TokenConfig.Name` becomes `Subject.Token`—a purpose name, not token ciphertext. `Applicant` is retained only for configuration traceability.

## Tool admission and selectors

Admission looks only at labels in the tool registry. A match in any `deny` rule rejects the request; otherwise it must match at least one `allow` rule. No allow match also rejects (default deny). The same rule controls visibility in `tools/list` and execution through `tools/call`; a tool with no registered labels is unavailable in both. Admission runs before the plugin chain.

Selector syntax and semantics:

* Comma-separated conditions inside one selector are AND.
* Multiple selectors in an `allow` or `deny` list are OR.
* Supported forms are `key=value`, `key!=value`, `key in (a,b)`, `key notin (a,b)`, bare `key` (present), and `!key` (absent).
* `in` / `notin` must have one space on each side, and values must be parenthesized.
* A key may not contain operator characters or whitespace; a value may not contain `= ! ( ) ,`, but may contain spaces.
* Like Kubernetes, `!=` and `notin` match a missing key as well. To prevent a newly added, unlabeled tool from being allowed, pair related allow rules with a fallback such as `deny = ["!<key>"]`.
* An empty selector (empty or all whitespace) matches everything; however, a zero-value `Selector{}` not constructed through `Parse` matches nothing.
* During registration, `Match` receives the built-in `pkg` projection (the package name). Runtime tool labels also include built-in `name` (tool name) and `pkg`; these projections override same-named custom values and should not be set manually.

Registration-time filtering is determined jointly by `Enable` and `Match`. A valid selector that matches no tools registers zero tools and reports registered/filtered counts in the startup log.

## Registry lifecycle

Standalone:

```go
r := toolify.New(cfg, tools.RegisterAll)
// plugin.Install(r)
err := r.Start(ctx)
```

Embedded in an existing HTTP server:

```go
r := toolify.New(cfg, tools.RegisterAll)
h, routes, err := r.Handlers()
if err != nil { log.Fatal(err) }
mux.Handle("/mcp", h)
for pattern, handler := range routes {
    mux.Handle(pattern, handler)
}
defer r.RunStop(context.Background())
```

`New` creates the registry and registers generated tools; plugins then call `Named`, `Use`, `Route` / `RoutePublic`, `Config`, and so on to install themselves. `Start` listens itself and blocks until the context is canceled or the server exits; `Handlers` does not listen and only returns the handler and routes. Both perform base configuration loading, config claiming, required-plugin, selector, and plugin build-hook checks.

With the current implementation, assembling `Handlers` and running build hooks are idempotent: middleware is installed only once, and each build hook runs at most once in registration order. A hook error or panic fails startup and prevents later hooks from running. Hooks should only validate and log; they must not call `Use`, `Tool`, `Route`, `RoutePublic`, `Named`, `Config`, or `OnBuild`. Registry changes from these calls are rejected. `OnStop` may be registered from a hook.

`RunStop` runs cleanup hooks and is idempotent; a panic in one cleanup hook does not prevent later hooks. The base also cleans up automatically when startup fails. A registry whose cleanup has run cannot be started, mounted, or assembled with `Handlers` again; retry by creating a new registry and reinstalling plugins. Duplicate `Route` patterns—including duplicates across `Route` and `RoutePublic`—also fail startup.

Standalone tokens use stateless HTTP and owner routing. Tokens with `[tokens.a2a]` each have an isolated Go SDK session store. Each delegated request must use the bearer associated with its session. The current tool call and its `elicitation/create` responses must reach the same replica, so configure session affinity. Delegated calls bypass argument-based owner routing. See [delegated confirmation](../plugins/confirm/README.md#delegated-confirmation).

## HTTP routes and prefixes

`Route(pattern, h)` registers a plugin route requiring token authentication; `RoutePublic(pattern, h)` explicitly registers an unauthenticated route, suitable for health checks. The patterns `Mount(prefix, mountFunc)` hands to the host are already prefixed actual paths; the host must mount them verbatim and must not rewrite or re-prefix them. Authenticated routes are not exposed until token authentication is ready.

The layout is fixed: the MCP endpoint lands on `prefix` itself (`/` for an empty prefix) and plugin routes land under `prefix + "/plugin"`. That same prefix drives plugin addresses generated by `RoutePath` / `PublicURL` and forwarding target paths for owner routing — all three come from one place, and only the `Mount` argument can change it. All replicas must use the same prefix. `Mount` additionally verifies that every owner-routed pattern has a matching route, failing startup when they disagree. `SelfAddr` must be the directly dialable `host:port` of this replica (a load-balancer address makes every replica look identical); links handed outward come from `PublicBaseURL`, which may be a domain or VIP.

## Trace context

Log ids are W3C trace-ids. Every request to the MCP endpoint and every plugin route passes through `HTTPTrace`, outermost in the chain (`HTTPTrace → HTTPHeaders → authentication → transport selection → MCP handler`), so even `401` responses and forwarded requests carry a trace-id. No configuration is needed and both deployment modes follow one rule:

| Request context on arrival | Behavior |
|---|---|
| A local span already exists (embedded in a host whose tracing middleware created one, e.g. gf) | Adopt it: no extra span, no header parsing. Log ids equal the host's trace-id. |
| Only a remote span context (the host extracted headers but did not start a span) | Start a server span as its child. |
| Nothing (`Start`, or a host without tracing) | Extract `traceparent` (and whatever the host's global propagator understands, e.g. B3), then start a server span. A missing or malformed header starts a new trace. |

* Extraction always includes W3C TraceContext explicitly, because otel's global propagator is a no-op unless the host sets one; the host's global propagator is combined with it, and W3C wins when both are present.
* Spans use the global `TracerProvider`. The runtime never configures exporters: call `otel.SetTracerProvider` in the host's `main` to export spans. With the default no-op provider, log correlation still works — when no upstream context exists the runtime generates a trace-id itself.
* Server spans are named `<METHOD> <route>`, where route is the `Mount` prefix (`/` at root) or the plugin route's mounted pattern, and carry `http.request.method`, `url.path`, `server.address` and `http.response.status_code`; `5xx` marks the span as error.
* The response carries `traceresponse: 00-<trace-id>-<span-id>-<flags>` (W3C Trace Context Level 2), so callers that did not send `traceparent` can still look up logs.
* `LogIDFromContext(ctx)`, `Call.LogID`, the `logid` log field and audit's `Event.LogID` are the 32-character lowercase hex trace-id.
* Owner forwarding is the hop that leaves a replica: it starts an `owner forward` client span, replaces inbound trace headers with its own context, and strips the owner's `traceresponse` so the caller receives exactly one. See [Owner routing](owner-routing.md).
* Outbound HTTP calls made by tool code are not traced by the runtime and no global transport is patched (most tool downstreams are third parties). Tools that want it can use `otelhttp.NewTransport` or gf's `gclient` with the tool's ctx, which already carries the span.

The former `[log].logid_header` and the `X-Log-Id` header were removed; a configuration that still contains `[log]` fails startup as an unclaimed key.

## Plugin security boundary

Plugins run inside the process trust boundary and are not sandboxes. Middleware may read and modify `Call`; `Call.Tool` and `Call.Args` are written back into the synthesized MCP request before downstream execution, so changing the tool name or arguments changes what is actually executed. Plugins must be reviewed and must not turn untrusted input directly into tool selection or argument rewriting. `Call.Headers` is a snapshot, and the base strips `Authorization`, `Proxy-Authorization`, `Cookie`, and `Set-Cookie`; plugins must not put credentials back into logs or results. Shared `Call.Meta` keys should use agreed constants or a plugin-name prefix.

Replica ownership, `RegisterOwnerRouted`, `RegisterOwnerRoutedRoute`, peer allowlists, and forwarding boundaries for stateful plugins are covered in the [owner routing document](owner-routing.zh-CN.md) and are not repeated here.
