# Code Generation

English | [简体中文](code-generation.zh-CN.md)

Return to the [root README](../README.md).

This document explains how `cmd/mcpgen` wraps Go functions as MCP tools. The generator reads Go AST and `go/types` information and emits compilable wrappers; runtime execution does not depend on reflection over function signatures.

## Annotation syntax

Annotations must appear in the function's godoc (`//` comments). A tool needs at least one `// mcp:tool` line. Supported markers:

| Marker | Syntax | Purpose |
| --- | --- | --- |
| Tool marker | `mcp:tool` | Select the function for tool generation. The `=` form is also accepted, but its value is ignored. |
| Tool name | `mcp:name=<name>` | Override the default tool name. The value is written verbatim into generated code. |
| Labels | `mcp:labels=k=v,k2=v2` | Declare string labels for the tool. Multiple markers are merged; duplicate keys, empty entries, and invalid keys/values are errors. |
| Parameter binding | `mcp:bind=<param>:<Type>` | Specify the concrete Go type used for a generated input field, mainly for interface parameters. Separate multiple bindings with new lines or `;`. |
| External import | `mcp:import=<path>` | Add an import path to the generated file for external types used by `mcp:bind`. Separate multiple imports with multiple markers or `;`. |
| Optional parameters | `mcp:optional=<p1>,<p2>` | Mark the listed parameters (Go names) optional: excluded from `required` and also accepting `null`. Pointer parameters are optional automatically. Multiple markers are merged. See [Optional parameters](#optional-parameters). |
| Output form | `mcp:output=text` | Emit the return value as plain text (strings verbatim, other values as 2-space-indented JSON) instead of `{"result": ...}`; no structuredContent. See [Plain-text output](#plain-text-output). |
| Parameter description | `param: <name> — <description>` | Generate a `jsonschema` description for an input field. `-` may also be used as the separator. |

`mcp:labels` entries are split at the first `=`; the key must be non-empty and may not contain `= ! ( ) ,` or whitespace. A value may not contain `= ! ( ) ,`, but may contain spaces. `mcp:bind` is split at the first `:`. A bare type name resolves to `src.<Type>` from the source package; an expression containing a dot is used verbatim, such as `auth.User`. A binding only changes the generated input-field type; it does not change the original function signature.

Example:

```go
// Lookup looks up an object.
//
// param: id — object ID
// mcp:tool
// mcp:name=objects__lookup
// mcp:labels=capability=read,risk=none
func Lookup(id string) (Object, error) { /* ... */ }
```

Every `mcp:` marker other than `mcp:tool` is validated. Unknown markers and an empty `mcp:labels` / `mcp:optional` make generation fail; errors include the source file and line number. Marker names are case-sensitive. Parameter descriptions only match parameters that actually exist in the function; an omitted description does not add default text.

## Tool metadata and input schema

The default tool name is `<package>__<function_name_snake_case>`, for example `greeter.Greet` becomes `greeter__greet`. An explicit `mcp:name` takes precedence. Every final tool name must match `^[A-Za-z0-9_-]{1,64}$` (the constraint most MCP clients and model APIs enforce); `mcpgen` rejects anything else, including names containing `.`. The description comes from godoc: after the conventional function-name prefix is removed, the first paragraph becomes the opening sentence and the remaining text is organized into paragraphs; ordinary line breaks fold into spaces and paragraphs are joined with ` | `. The description is written to `mcp.Tool.Description`.

One input struct is generated for each function:

* The Go parameter name is capitalized to form the field name.
* The JSON field name is the parameter name in snake_case.
* `param:` text is written into the `jsonschema` struct tag.
* Field types come from `go/types`; the source package is referenced through the `src` alias in the generated file, while other packages use their package name and are imported automatically.
* mcpgen preserves the original Go field type; the schema is primarily produced by the `jsonschema-go` reflector. The stable type levels documented here are:

  | Go type | JSON Schema type |
  | --- | --- |
  | `string` | `string` |
  | `bool` | `boolean` |
  | signed or unsigned integer | `integer` |
  | `float32` / `float64` | `number` |
  | slice / array | `array` |
  | map / struct | `object` |

  The schemas of concrete types such as `[]byte`, `time.Time`, and `json.RawMessage` are determined by the `jsonschema-go` reflector, not by an mcpgen-specific contract. Apart from [optional parameters](#optional-parameters), the generator does not adjust `required` or add business constraints; other schema details follow the generated result and the reflector.

An `interface{}` (including an empty interface nested recursively in a pointer, slice, array, map, or struct field) cannot be constructed from JSON directly as a concrete Go value. Without a binding, the generator uses `runtime.AnyInputSchema[T]()` for the input struct: an unconstrained node explicitly permits the six JSON types `object`, `array`, `string`, `number`, `boolean`, and `null`. This is only a schema union; the function still receives `interface{}`. If the interface needs a concrete structure, use:

```go
// Apply applies a patch.
//
// mcp:tool
// mcp:bind=patch:Patch
func Apply(patch interface{}) error { /* ... */ }
```

`Patch` is generated as `src.Patch`; for an external type, declare its import as well:

```go
// mcp:bind=user:auth.User
// mcp:import=example.com/project/auth
```

`mcp:bind` does not infer external imports and does not check whether the binding name corresponds to a parameter; an unmatched binding generates no input field. The binding type must compile in the generated file. A non-empty interface without a binding generally cannot be constructed correctly by JSON Schema/reflection and is unsupported input; use a concrete type or an explicit binding.

## Optional parameters

By default every parameter is required (listed in the schema's `required`). A parameter is optional when:

* **It is a pointer**, e.g. `limit *int`. This is automatic. When the argument is omitted or `null`, the function receives `nil`, so it can tell "not passed" apart from "passed the zero value".
* **It is named in `mcp:optional=<p1>,<p2>`** (Go parameter names; multiple markers are merged). When omitted or `null`, the function receives the type's zero value; use this when the zero value means "use the default".

The input field of an optional parameter carries `,omitempty` (jsonschema-go uses it to leave the field out of `required`), and the tool's schema is set with `runtime.InputSchema[T]()`, which extends `AnyInputSchema` by letting every top-level optional property also accept `null`. Tools without optional parameters generate exactly the same code as before.

```go
// Search searches papers.
//
// param: query — keywords
// param: limit — max results, default 10
// param: from — start date YYYY-MM-DD
// param: categories — category filter
// mcp:tool
// mcp:optional=limit,categories
func Search(ctx context.Context, query string, limit int, from *string, categories []string) ([]Paper, error)
```

Only `query` is required in the generated schema; `limit` has type `["null","integer"]`. Naming a parameter that does not exist in `mcp:optional` (a typo, the JSON name, or ctx), or leaving the marker empty, is an error.

## Context parameter

If the first parameter has type `context.Context` (a name of `_` is also accepted), the generated handler passes the request context to it. This parameter is not part of the input struct or JSON Schema, takes no `param:` description, and does not count as an unnamed parameter. The context is the one the handler received: values the host placed around `Mount`, the logid (`runtime.LogIDFromContext`), the caller (`runtime.SubjectFromContext`), and the request headers (`runtime.HeadersFromContext`). This document makes no promise about cancellation semantics.

`context.Context` anywhere other than the first position is a generation error.

## Method tools

`mcp:tool` also works on methods of exported named types, with either a value receiver `(t T)` or a pointer receiver `(t *T)`; the underlying type of `T` is not restricted. The default tool name is `<package>__<method_name_snake_case>` (the type name is not included); `mcp:name` still takes precedence. A method tool is bound to an instance supplied by the host, so a tool that needs no state should be written as a package function instead.

When any configured package contains a method tool, `all_gen.go` exposes one field per receiver type, named `<PkgIdent>_<RecvType>` with type `*<pkg>.<RecvType>` (for both value and pointer receivers), and `NewRegistrar`; `RegisterAll` is **not** generated in that case:

```go
// all_gen.go (generated)
type Impls struct {
	Greeter_Desk *src_greeter.Desk
}

func NewRegistrar(impls Impls) (runtime.Registrar, error)
```

The runnable example defines the receiver and a ctx-aware method in `example/greeter`:

```go
type Desk struct{ Greeting string }

// mcp:tool
func (d *Desk) Welcome(ctx context.Context, name string) (string, error) { /* ... */ }
```

and the host passes the instance when assembling the server:

```go
reg, err := tools.NewRegistrar(tools.Impls{
	Greeter_Desk: &greeter.Desk{Greeting: "Welcome"},
})
if err != nil { return err }
r := toolify.New(cfg, reg)
```

Instance contract:

* The host creates the instance and closes it (for example `defer db.Close()`); toolify neither constructs nor closes it.
* There is one instance per receiver type, shared by all requests.
* Methods are called concurrently. Do not keep per-request mutable state on the instance.
* A nil field makes `NewRegistrar` return an error such as `tools.Impls.Greeter_Desk 为 nil：工具 greeter__welcome 需要它` (tool names in source order). The check is independent of `Enable` / `Match`: the instance is required even if every tool that uses it is filtered out.

A package that contains only package functions keeps its own `<package>_gen.go` unchanged. `RegisterAll` is generated exactly as before only when no configured package has method tools; otherwise `NewRegistrar` replaces it. `Register_<Pkg>` of a package with method tools takes one extra `*<pkg>.<RecvType>` argument per receiver type, sorted by type name.

## Generation-time errors

The following are rejected at generation time, with `file:line` in the message, for package functions and methods alike (the English key phrase is part of the message):

| Written as | Error contains | Instead |
| --- | --- | --- |
| Unexported function or method | `unexported function` | Export it. |
| Generic function | `generic function` | Write a non-generic wrapper. |
| Variadic parameter | `variadic parameter` | Use a slice parameter. |
| Unnamed or `_` parameter (other than a leading ctx) | `unnamed parameter` | Name the parameter. |
| Two parameters with the same field/JSON name after capitalization or snake_case | `parameter name collision` | Rename a parameter. |
| A name in `mcp:optional` is not a parameter of the function | `mcp:optional: unknown parameter` | Use the Go parameter name. |
| `mcp:output` value other than `text` | `unsupported mcp:output` | Remove the marker or use `text`. |
| `mcp:output=text` on a function without a non-error return value | `mcp:output=text requires a return value` | Remove the marker, or return the value to emit. |
| `context.Context` not first | `context.Context must be the first parameter` | Move it to the first position. |
| Unexported receiver type | `unexported receiver type` | Export the type, or use a package function. |
| Generic receiver type | `generic receiver type` | Use a non-generic wrapper type. |
| Two configured packages with the same package name | `duplicate package name` | Rename one package; names must be unique within a run. |
| Two tools with the same final name (across all packages, after `mcp:name`) | `duplicate tool name` | Rename one with `mcp:name=`. |
| Two generated identifiers (handler, input type, `Register_<Pkg>`, or `Impls` field) are the same, e.g. function `Orders_Get` and method `(*Orders).Get` | `generated identifier collision` | Rename one of the functions, methods or types (or a package) so the generated names differ. |

## Return values, errors, and generated files

The wrapper handler calls the source function directly. Return-value rules:

* No return values: the result is empty.
* One non-`error` return value: emitted as described in "Output shape of a value" below.
* A single `error` return value: success has an empty result; a non-nil error becomes an MCP tool error.
* Two return values whose second value is `error`: the first value is emitted as described in "Output shape of a value".
* Multiple return values: wrap them in a map. Named return values use snake_case keys; unnamed or `_` returns use `result0`, `result1`, and so on. If the last value is `error`, omit it from the map and turn a non-nil error into an MCP tool error.
* Two or more non-error return values also follow the map rule above.

**Output shape of a value.** The result is written to structuredContent, and the same JSON is also placed in `content` as text. MCP requires structuredContent to be a JSON object; the generator picks the shape from the return value's **static type**, so a tool's shape never depends on the data:

| Return type | structuredContent |
| --- | --- |
| struct value | the object itself |
| `*struct` | the object itself; the struct's zero value when nil |
| map | the object itself; `{}` when nil |
| slice, array, basic type, interface | `{"result": <value>}` |
| a type with `MarshalJSON` / `MarshalText` (including `time.Time`; judged by the method set of `*T`) | `{"result": <value>}` |

Prefer returning a named struct with json tags, e.g. `SearchResult{Hits []SearchHit; Total int}`, over a bare `[]SearchHit`: the output is the object itself without a `result` layer, fields such as `total` or `next_cursor` can be added later without breaking callers, and field names help the model understand the result.

> Compatibility: before v0.8.0 every single return value was wrapped as `{"result": ...}`. Tools returning a struct, `*struct`, or map lose that layer in structuredContent after upgrading; callers reading `structuredContent.result` must be adjusted.

**Return-field descriptions (off by default).** With `output_desc = true` at the top level of mcp.toml, `jsonschema:"..."` tags on the fields of the return type are rendered into a compact summary appended to the tool description — the same convention as `param:` docs for inputs, parsed by the same library (jsonschema-go):

```go
type Item struct {
	ID string `json:"id" jsonschema:"item ID"`
}
type SearchResult struct {
	Hits  []Item `json:"hits" jsonschema:"matching items"`
	Last  Item   `json:"last" jsonschema:"most recent item"`
	Total int    `json:"total" jsonschema:"total matches"`
}
```

renders as `… | 返回: {hits: [Item] matching items; last: Item most recent item; total: integer total matches} | 其中 Item: {id: string item ID}`.

* Nested types are expanded fully; there is no depth limit.
* A named struct referenced two or more times is expanded once: references show the type name, and definitions follow in a trailing "其中" segment in order of first appearance. Types referenced once are inlined.
* No length limit by default. Hosts may set `Config.OutputDescMaxRunes`; longer summaries are truncated with a Warn log.
* Nothing is appended when no field has a description, or when schema inference fails (a Warn is logged).
* A tag must not be empty or start with `WORD=` (an `=` before the first whitespace) — jsonschema-go reserves that form for future options. Descriptions without spaces (common in Chinese, e.g. `1=无丢包`) hit this. mcpgen reports it at generation time with the field's position; add a space before `=` or reword.
* No outputSchema is declared; structuredContent is unaffected. `go run ./cmd/listtools` shows the final description and its length.
* Off by default because it noticeably grows tools/list and the caller's context. The switch is read once before tools are registered; changing it needs a restart.

A generated handler represents a business `error` as the error result of the MCP `CallToolResult`, rather than as a protocol-level error. Generated code also includes `Register_<Package>` for each source package and a global `all_gen.go`; registration filters tools through `RegisterOptions.Allow` and records tool labels in the runtime registry.

### Plain-text output

With `mcp:output=text`, the structured wrapping above is replaced by plain-text `content` produced by `runtime.ToolJSONText`: a `string` return value is emitted verbatim, any other value (including the map built from multiple return values) as 2-space-indented JSON; no structuredContent is sent. A non-nil error still becomes an MCP tool error. Use it for tools that must reproduce an existing service's text output byte for byte. In MCP, `content` is required and structuredContent optional, and models read the `content` text, so plain-text output is fully compatible with clients.

`mcp:output` only accepts `text`; using it on a function that returns only `error` or nothing is an error.

### Limitations

The generator only handles function declarations with `mcp:tool` and Go packages loadable by `go/packages`; package loading, type checking, and template formatting failures stop generation. It does not generate business validation or `outputSchema` for return values, and it does not guess a concrete structure for arbitrary `interface{}` values. Regenerate and compile-check after changing a function signature, package name, or external type.

## mcpgen.yaml and the generation command

The configuration is YAML and has only these fields:

```yaml
output:
  dir: ./tools
packages:
  - example.com/your/module/greeter
```

`packages` is the list of package paths to scan; `output.dir` is the output directory. The configuration path is supplied with `-config` and defaults to `mcpgen.yaml` in the current working directory. The output directory is resolved relative to the configuration file, then converted to an absolute path. A missing configuration file, invalid YAML, or failure to load any package exits; a missing output directory is created automatically.

A package normally contains:

```go
//go:generate go run github.com/fzxbl/mcp-toolify/cmd/mcpgen -config ./mcpgen.yaml
```

Then run `go generate`. The generator overwrites the corresponding `<package>_gen.go` and `all_gen.go`. By project convention, generated files are regenerated locally by consumers and should not be committed; generated output under the example directory is also ignored by `.gitignore`.

## cmd/listtools

`cmd/listtools` starts the example tools MCP server over an in-memory transport to inspect the names, descriptions, and schemas actually exposed:

```bash
go run ./cmd/listtools
go run ./cmd/listtools -short
go run ./cmd/listtools -json
```

By default it prints each tool's name, description, input schema, and output schema. `-short` prints the tool name and at most the first 100 bytes of the first description line per row, without schemas; truncation preserves valid UTF-8. `-json` prints the complete tool list, including schemas, as indented JSON and disables HTML escaping. If both are specified, `-json` takes precedence.

The command also supports `-enable` (comma-separated package allowlist), `-match` (label selector), `-grep` (tool-name substring), and `-call <name> -args <json>`. A syntax error in `-match` exits immediately; an empty selector filters nothing.
