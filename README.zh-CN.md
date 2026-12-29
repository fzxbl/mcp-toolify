# mcp-toolify

[English](README.md) | 简体中文

[![Go Reference](https://pkg.go.dev/badge/github.com/fzxbl/mcp-toolify.svg)](https://pkg.go.dev/github.com/fzxbl/mcp-toolify)
[![Go 1.25+](https://img.shields.io/badge/Go-1.25%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![MCP](https://img.shields.io/badge/MCP-Model%20Context%20Protocol-6E56CF)](https://modelcontextprotocol.io)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

`mcp-toolify` 用于把普通 Go 函数转换为 [Model Context Protocol](https://modelcontextprotocol.io) 工具。它由代码生成器和运行时组成：生成器读取函数签名与 godoc，运行时负责通过 Streamable HTTP 对外提供 MCP 服务。项目依赖官方 Go MCP SDK，可独立运行，也可嵌入已有 HTTP 服务。

## 核心能力

- **注解驱动生成**：为函数添加 `// mcp:tool`，运行 `go generate`，即可生成类型化 wrapper、输入结构体、JSON Schema 和注册代码。
- **运行期无反射**：生成的 wrapper 直接调用目标函数，函数签名变化会在编译阶段暴露。
- **统一运行时**：提供 Streamable HTTP、工具注册、token 认证与 selector 准入、W3C trace context、owner routing 和中间件链。
- **插件化策略**：审计、大结果落盘及部署方自定义策略通过插件安装，不进入基座。
- **灵活部署**：支持独立启动、嵌入现有服务和多副本部署。

## 工作原理

最小闭环如下：

```text
// mcp:tool
    ↓ go generate
生成 wrapper、输入 struct、JSON Schema、RegisterAll
    ↓
toolify.New(..., tools.RegisterAll)   // 含方法工具时改用 tools.NewRegistrar(...)
    ↓
Start(ctx) 或 Handlers()
```

## 快速开始

1. 定义工具函数：

```go
package greeter

// Greet 生成一句问候语。
//
// param: name — 要问候的名字
// param: excited — 是否添加感叹号
//
// mcp:tool
// mcp:labels=capability=read,risk=none
func Greet(name string, excited bool) string {
	msg := "Hello, " + name
	if excited { msg += "!" }
	return msg
}
```

2. 在 module 中创建 `mcpgen.yaml`：

```yaml
output:
  dir: ./tools
packages:
  - github.com/you/yourmod/greeter
```

3. 在同目录的 Go 文件中添加生成指令并运行：

```go
//go:generate go run github.com/fzxbl/mcp-toolify/cmd/mcpgen -config ./mcpgen.yaml
```

```bash
go generate ./...
```

5. 准备 `mcp.toml`。token 认证不能关闭，配置中必须至少包含一个 `[[tokens]]`：

```toml
[[tokens]]
token = "replace-with-a-random-secret"
name = "readonly-agent"
applicant = "your-id"
allow = ["capability=read,risk=none"]
deny = ["!capability", "!risk"]
```

   不想把 token 写进文件时，把 `token = ...` 换成 `token_env = "MCP_TOKEN_READONLY"`，从环境变量读取。

6. 组装服务：

```go
package main

import (
	"context"
	"log"
	toolify "github.com/fzxbl/mcp-toolify"
	"github.com/you/yourmod/tools"
)

func main() {
	r := toolify.New(toolify.Config{Addr: ":8011", ConfigPath: "./mcp.toml"}, tools.RegisterAll)
	if err := r.Start(context.Background()); err != nil { log.Fatal(err) }
}
```

```bash
go generate ./example/...
go run ./example/cmd/server -addr :8011 -config ./example/conf/mcp.toml
```

```bash
curl -sS localhost:8011 \
  -H 'Authorization: Bearer replace-me-readonly' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"greeter__greet","arguments":{"name":"world","excited":true}}}'
```

示例里还包含一个方法工具，因此它用 `tools.NewRegistrar(tools.Impls{...})` 装配，而不是 `tools.RegisterAll`；详见[方法工具](docs/code-generation.zh-CN.md#方法工具)。

## 注解概览

注解写在导出函数的 godoc 中：

- `mcp:tool`：将函数（或导出类型的方法）暴露为工具。首个 `context.Context` 参数接收请求 ctx，不进入 schema。方法工具需要宿主经 `tools.NewRegistrar(tools.Impls{...})` 提供实例（此时不再生成 `RegisterAll`）。
- `mcp:name=<name>`：覆盖默认工具名；默认格式为 `<包名>__<函数名 snake_case>`。
- `mcp:labels=k=v,k2=v2`：声明不透明 labels，供注册过滤、token 准入和插件使用。
- `mcp:bind=<param>:<Type>`：将接口参数绑定到可由 JSON 构造的具体类型。
- `mcp:import=<path>`：引入 `mcp:bind` 使用的外部类型。
- `mcp:optional=<p1>,<p2>`：把列出的形参标为可选（不进 required，接受 `null`）。指针形参自动可选。
- `mcp:output=text`：返回值以纯文本输出（字符串原样，其他值为缩进 JSON），不下发 structuredContent。
- `param: <name> — <description>`：生成参数的 JSON Schema 描述。

labels 是不透明键值，基座不解释自定义 key。`name` 和 `pkg` 是基座投影的内置 label，匹配时会覆盖工具声明的同名值，因此不应自行设置。

selector 采用 k8s 风格语义：单条 selector 内的条件是 AND，多条 selector 之间是 OR；`!=` 与 `notin` 对缺失 key 也会匹配；空 selector 匹配全部。完整生成规则见[代码生成文档](docs/code-generation.zh-CN.md)。

## 认证与工具准入

token 认证始终开启。`Config.ConfigPath` 必填，指向的 TOML 文件必须包含至少一个 `[[tokens]]`；缺少配置或 token 时服务拒绝启动。

每个 token 通过 `allow` 和 `deny` selector 控制工具访问：

- `deny` 优先于 `allow`。
- 两者都不匹配时拒绝。
- `tools/list` 与 `tools/call` 使用同一规则，工具可见性与可执行性保持一致。
- HTTP 请求使用 `Authorization: Bearer <token>`。

调用方提供的身份头默认不受信任。仅在可信网关已经认证用户并覆盖这些请求头时，才应启用 `trust_identity_header`。机器人或服务账号应使用 `identity = "fixed:<id>"` 将身份绑定到 token。

## 插件机制

插件是提供以下入口的普通 Go 包：

```go
func Install(r *runtime.Registry) error
```
安装顺序就是中间件的洋葱顺序，先安装的插件位于外层。推荐顺序为：

```text
audit ▸ 策略插件 ▸ spill
```
audit 位于最外层，用于异步、尽力而为地把调用上下文交给宿主注册的 Sink，详见 [audit 文档](plugins/audit/README.zh-CN.md)。策略插件 whitelist、confirm 位于两者之间，按此顺序安装：whitelist 按人放行受控工具，文档见 [whitelist 文档](plugins/whitelist/README.zh-CN.md)；confirm 的文档见 [confirm 文档](plugins/confirm/README.zh-CN.md)。spill 位于最内层，将超阈值结果写入本地文件并返回摘要与访问入口，详见 [spill 文档](plugins/spill/README.zh-CN.md)。

部署所需插件应通过 `required_plugins` 声明；缺少任一插件时启动失败。插件位于进程信任边界内，不是沙箱：插件可以改写 `Call.Tool` 和 `Call.Args`，改写内容会影响最终执行，因此只应安装经过审查的插件。开发接口与约束见[插件开发文档](docs/plugin-development.zh-CN.md)。

## 运行方式

独立运行时调用 `r.Start(ctx)`，由 runtime 创建并管理 HTTP server。

嵌入已有服务时调用 `r.Mount(prefix, mountFunc)`：宿主只说一次「挂在哪」，基座据此把 MCP 端点与全部插件路由交回来挂载。

```go
r := toolify.New(cfg, tools.RegisterAll)
defer r.RunStop(context.Background())
if err := r.Mount("/mcp", func(pattern string, h http.Handler) {
	mux.Handle(pattern, h) // 需要通配符的 router 在这里补：pattern+"*"
}); err != nil {
	log.Fatal(err)
}
```

MCP 端点落在 `prefix` 本身，插件路由落在 `prefix + "/plugin"` 之下。同一个前缀还决定插件给 agent 的绝对 URL 与副本间转发的目标路径，所以**不要在 mountFunc 里改写 pattern**（再套 `StripPrefix`、再加一层前缀）——要换挂载点就改 `Mount` 的参数。`Mount` 还会在启动期校验「插件登记的 owner 路由都有对应路由」，不一致直接返回 error。

嵌入模式退出前必须调用 `RunStop`，以释放插件持有的文件、连接和后台协程。需要完全自己组装 handler 时仍可用 `r.Handlers()`（那时没有挂载前缀，等于挂在根上）。更多生命周期与配置说明见[运行时文档](docs/runtime.zh-CN.md)。

基座与插件的全部运维日志（准入拒绝、`tools/list` 过滤、启动摘要、审计丢事件、spill 落盘失败）都经 `Config.Logger` 输出，带级别和 `logid` 字段。`*slog.Logger` 可直接传入，其它 logger 实现 `Log` 这一个方法即可，见[日志](docs/runtime.zh-CN.md#日志)。

## 多副本部署

有状态资源使用 owned ID 编码属主副本。工具调用通过 `RegisterOwnerRouted(tool, param)` 声明承载 ID 的参数；插件 HTTP 路由通过 `RegisterOwnerRoutedRoute(pattern, extractor)` 声明属主提取方式。请求只会转发到 peer 白名单中的副本，并在属主副本上重新执行 token 认证。

所有副本必须使用一致的路由前缀，并正确配置 `SelfAddr`（本副本直连 host:port，即副本身份）与 peer 列表或服务发现；交给外部的链接取 `PublicBaseURL`，它可以是域名/VIP。当前副本间转发使用明文 HTTP，并透传调用方的 Bearer token；跨机部署需要在 peer 之间增加 TLS，或改用内部凭据。详见 [owner routing 文档](docs/owner-routing.zh-CN.md)。

## Compact 渐进式工具发现

保持原来的 Go 函数和生成命令。已有 `capability=read,risk=none` 或 `capability=write,risk=high` 标签的工具可以直接参与自动汇聚。在已有 `mcp.toml` 的顶层配置之后添加独立的表，重启服务并刷新客户端工具列表。

```toml
[compact]
mode = "auto"
```

例如 `inventory` 包有 20 个读工具时，客户端可以这样查询节点。

1. 调用 `inventory__help`，传 `{"query":"node list","detail":"auto"}`。唯一命中时返回操作摘要和 `params_schema`。
2. 调用摘要里的 `entry`，例如 `inventory__read`，传 `{"operation":"node_list","params":{"cluster":"c"}}`。无参传 `params:{}`。已知参数可以直接执行。

### 只汇聚指定工具

显式分组不受数量阈值影响。以下示例复用原有 selector，保留文档和终端工具。没有配置路由时自动生成读写入口，空入口不会出现在列表中。

```toml
[compact]
mode = "groups"
exclude = ["capability=exec"]

[[compact.groups]]
package = "inventory"
relaxed_search = true
match = "risk in (none,high)"
exclude = ["name=inventory__docs"]
description = "查询和管理库存。空参列服务，query 搜索，operation 查看参数和执行入口。"
```

如果只需改变分组方式，可在上面的表里设 `name = "assets"`，默认入口就变成 `assets__help`、`assets__read` 和 `assets__write`。跨包时省略 package，填写 name 和 `match = "pkg in (inventory,quota)"`。package、group 标签和 match 同时提供时必须全部匹配。

### 自定义自动规则和路由

```toml
[compact]
mode = "auto"
match = "pkg in (inventory,quota),!internal"
group_by = "domain"
exclude = ["name=inventory__docs", "standalone"]
min_tools = 8
min_schema_bytes = 8192
page_size = 10

[[compact.routes]]
name = "{group}__query"
match = "capability in (read,inspect),risk=none"
labels = { capability = "read", risk = "none" }
description = "查询 {group}，用 {help} 查看参数。"

[[compact.routes]]
name = "{group}__change"
match = "capability=write,risk=high"
labels = { capability = "write", risk = "high" }
```

- `mode` 可选 `off`、`groups`、`auto`。仅声明 `[[compact.groups]]` 时默认 groups。未配置时框架沿用原始工具。Go 设置 `cfg.CompactPolicy = toolify.AutoCompact()` 或 `toolify.CompactPackages("inventory", "quota")` 可覆盖文件策略。优先级为 `Config.CompactPolicy`、文件 `[compact]`、旧的 `Config.Compact`。
- 只处理 `toolify.New` 同步 registrar 内通过注册过滤且由 `runtime.AddTool` 登记的工具。全局 match、各分组 match、路由 match 都在原工具完整标签（含 name、pkg）上执行。exclude 列表中命中任意一项即排除。排除后保留独立入口。要彻底禁用工具，请使用注册过滤或 Token 授权。
- 自动模式先应用显式分组。剩余工具按 `group_by` 指定的标签汇聚，默认取 group，缺失或为空时取 pkg。指定 `group_by = "pkg"` 可始终按包汇聚。带 `compact=false` 的工具保持独立。自动模式跳过已登记属主路由的工具，显式分组请排除这些工具。
- 自动分组在成员数达到 8 或输入 Schema 的 JSON 总字节数达到 8192 时生效，且必须减少入口数量。单独设置一个正阈值时只判断该项，两者均为 0 时使用默认值。阈值在注册过滤后、Token 准入前计算。
- 默认路由分别匹配 `capability=read,risk=none` 和 `capability=write,risk=high`。自定义 `[[compact.routes]]` 替换默认值，`[[compact.groups.routes]]` 只覆盖所在组。路由名使用完整工具名或 `{group}` 模板。组的 help 可指定完整帮助入口名，路由描述可引用 `{help}`。未匹配路由时自动组保留独立工具并告警，显式组启动失败。多组或多路由冲突、重复 operation、重复入口也会报错。
- operation 优先使用 `operation` 标签，否则去掉工具名的 `包名__` 前缀。可选 `service=alarm_rules` 会把 `alarm_rules_list` 转成 `alarm_rules.list`。不猜测下划线的层次。服务名取 service、带点操作的首段或包名。可在 `mcp:labels` 加 `keywords=节点 GPU 机器` 提高命中率。
- help 空参返回服务计数和可见操作总数 `total`。用 `{"list_all":true,"limit":50}` 跨服务分页，或组合 `service`、`query` 搜索。每页默认 10 条，`limit` 最大 100。将 `next_offset` 作为下一次的 `offset`。列表的 `total` 在权限和条件过滤后计算。
- 在显式分组中设置 `relaxed_search = true` 后，查询上限为 256 个字符。优先匹配操作名、描述、keywords 和参数名。未命中时用可见操作的文本切分中文，按命中词和字段排序。带点的方法名只走严格检索。查看 `match_mode`（strict、relaxed 或 none）、`hint` 和放宽结果中的 `matched_terms`。默认返回摘要，`detail="auto"` 只为唯一严格结果补 Schema。用 `operation` 查完整参数和执行入口。
- 成员的 `search_alias` 标签支持空格分隔的精确别名，例如 `items.list client.items.list`。查询可以带调用括号，参数不会传入执行入口。别名只用于发现。首条结果的 `search_hint` 可补充说明，`related_tools` 标签可指定空格分隔的同服务端独立工具名，结果只包含当前令牌可见的工具。独立文档工具可用 `runtime.LookupCompactOperation(ctx, "inventory__help", id)` 将规范 ID 或别名映射到当前请求可见的操作、入口和风险。
- Token allow 必须匹配原成员。入口的 deny 也生效。成员禁止直调，插件仍按原名、标签、参数执行，Call.Meta 增加 compact.entry 和 compact.operation。审计记录聚合准入拒绝，省略被拒参数。SDK 最终执行原有强类型 Handler。服务组装完成后不要修改底层 SDK 注册表。

## 文档索引

- [代码生成](docs/code-generation.zh-CN.md)
- [运行时](docs/runtime.zh-CN.md)
- [插件开发](docs/plugin-development.zh-CN.md)
- [Owner routing](docs/owner-routing.zh-CN.md)
- [Audit 插件](plugins/audit/README.zh-CN.md)
- [Confirm 插件](plugins/confirm/README.zh-CN.md)
- [Spill 插件](plugins/spill/README.zh-CN.md)
- [Whitelist 插件](plugins/whitelist/README.zh-CN.md)

## 许可

MIT，见 [LICENSE](./LICENSE)。
