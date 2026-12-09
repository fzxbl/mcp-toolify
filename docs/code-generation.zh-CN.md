# 代码生成

[English](code-generation.md) | 简体中文

返回[根 README](../README.zh-CN.md)。

本文说明 `cmd/mcpgen` 如何把 Go 函数包装为 MCP 工具。生成器读取 Go AST 和
`go/types` 信息，输出可编译的 wrapper；运行期不依赖函数签名反射。

## 注解语法

注解必须写在函数的 godoc（`//` 注释）中。一个工具至少需要一行
`// mcp:tool`。支持的标记如下：

| 标记 | 语法 | 作用 |
| --- | --- | --- |
| 工具标记 | `mcp:tool` | 选择该函数生成工具。也接受带 `=` 的形式，但值不参与生成。 |
| 工具名 | `mcp:name=<name>` | 覆盖默认工具名。值按原文写入生成代码。 |
| 标签 | `mcp:labels=k=v,k2=v2` | 给工具声明字符串标签。多个同名标记会合并；重复 key、空项、非法 key/value 会报错。 |
| 参数绑定 | `mcp:bind=<param>:<Type>` | 为参数指定生成输入字段的具体 Go 类型，主要用于接口参数。多条标记用多行或 `;` 分隔。 |
| 外部导入 | `mcp:import=<path>` | 把 import path 加入生成文件，供 `mcp:bind` 中的外部类型使用。多条标记或 `;` 分隔。 |
| 可选参数 | `mcp:optional=<p1>,<p2>` | 把列出的形参（Go 形参名）标为可选：不进 required，并接受 `null`。指针形参无需标注，自动可选。多条标记会合并。见[可选参数](#可选参数)。 |
| 输出形态 | `mcp:output=text` | 返回值以纯文本输出（字符串原样，其他值为 2 空格缩进 JSON），不包 `{"result": ...}`、不下发 structuredContent。见[纯文本输出](#纯文本输出)。 |
| 参数说明 | `param: <name> — <description>` | 为输入字段生成 `jsonschema` 描述。分隔符也可以是 `-`。 |

`mcp:labels` 的 `k=v` 以第一个 `=` 分隔；key 不能为空且不能包含
`= ! ( ) ,` 或空白，value 不能包含 `= ! ( ) ,`，但允许空格。`mcp:bind`
按第一个 `:` 分隔，裸类型名会解析为源包的 `src.<Type>`；含点号的类型表达式
按原文使用，例如 `auth.User`。绑定只影响生成输入字段类型，不改变原函数签名。

示例：

```go
// Lookup 查询对象。
//
// param: id — 对象 ID
// mcp:tool
// mcp:name=objects__lookup
// mcp:labels=capability=read,risk=none
func Lookup(id string) (Object, error) { /* ... */ }
```

`mcp:tool` 之外的 `mcp:` 标记会被校验。未知标记、空的 `mcp:labels` / `mcp:optional`
都会使生成失败；报错包含源文件和行号。标记名区分大小写。参数说明只匹配函数实际
存在的参数，未写说明不会补默认文本。

## 工具元数据和输入 Schema

默认工具名是 `<包名>__<函数名 snake_case>`，例如 `greeter.Greet` 生成
`greeter__greet`。显式 `mcp:name` 优先。最终工具名必须匹配 `^[A-Za-z0-9_-]{1,64}$`（主流 MCP 客户端与模型 API 的约束），含 `.` 等其它字符的名字会被 `mcpgen` 拒绝。描述来自 godoc：去掉函数名约定前缀后，
第一段作为首句，其余正文按段落整理；普通换行折叠为空格，段落之间使用 ` | `。
描述会写入 `mcp.Tool.Description`。

每个函数生成一个输入结构体：

* Go 参数名首字母大写成为字段名；
* JSON 字段名是参数名的 snake_case；
* `param:` 内容写入 `jsonschema` struct tag；
* 输入字段类型来自 `go/types`，源包以生成文件中的 `src` 别名引用，其他包使用
  包名并自动加入其 import；
* mcpgen 保留原 Go 字段类型；schema 主要由 `jsonschema-go` reflector 生成。当前
  文档只约定以下稳定的类型层次：

  | Go 类型 | JSON Schema 类型 |
  | --- | --- |
  | `string` | `string` |
  | `bool` | `boolean` |
  | 带符号或无符号整数 | `integer` |
  | `float32` / `float64` | `number` |
  | slice / array | `array` |
  | map / struct | `object` |

  `[]byte`、`time.Time`、`json.RawMessage` 等具体类型的 schema 由
  `jsonschema-go` reflector 决定，不作为 mcpgen 自定义契约。除[可选参数](#可选参数)外，
  生成器不自行调整 required，也不添加业务约束，其他 schema 细节也以生成结果和 reflector 为准。

`interface{}`（包括递归出现在指针、切片、数组、map 或结构体字段中的空接口）不能
直接由 JSON 构造为具体 Go 值。未绑定时，生成器为输入结构设置
`runtime.AnyInputSchema[T]()`：无类型约束节点显式允许
`object`、`array`、`string`、`number`、`boolean`、`null` 六种 JSON 类型。
这只是 schema 联合，函数仍收到 `interface{}`。若接口实际需要具体结构，应使用：

```go
// Apply 应用补丁。
//
// mcp:tool
// mcp:bind=patch:Patch
func Apply(patch interface{}) error { /* ... */ }
```

这里的 `Patch` 会生成成 `src.Patch`；外部类型则同时声明导入：

```go
// mcp:bind=user:auth.User
// mcp:import=example.com/project/auth
```

`mcp:bind` 不会自动推断外部 import，也不会检查绑定名是否对应某个参数；未匹配的
绑定不会产生输入字段。绑定类型必须能在生成文件中编译。非空接口若未绑定通常不能
由 JSON Schema/反射正确构造，属于不支持的输入，应改为具体类型或显式绑定。

## 可选参数

默认每个参数都是必填（进入 schema 的 `required`）。以下参数为可选：

* **指针形参自动可选**，例如 `limit *int`。没传或传 `null` 时函数收到 `nil`，
  可以区分「没传」与「传了零值」。
* **其他类型用 `mcp:optional=<p1>,<p2>` 显式声明**，按 Go 形参名填写；可写多行，
  会合并。没传或传 `null` 时函数收到该类型的零值，适合「零值即默认值」的参数。

可选参数的输入字段带 `,omitempty`（jsonschema-go 据此把它排除出 `required`），
工具改用 `runtime.InputSchema[T]()` 设置 schema：在 `AnyInputSchema` 的基础上
让顶层可选属性额外接受 `null`。没有可选参数的工具生成结果不变。

```go
// Search 搜索论文。
//
// param: query — 关键词
// param: limit — 返回条数，默认 10
// param: from — 起始日期 YYYY-MM-DD
// param: categories — 分类过滤
// mcp:tool
// mcp:optional=limit,categories
func Search(ctx context.Context, query string, limit int, from *string, categories []string) ([]Paper, error)
```

生成的 schema 中只有 `query` 是 required；`limit` 的类型为 `["null","integer"]`。
`mcp:optional` 写了不存在的形参名（拼写错误、写成 JSON 名或 ctx）或值为空都会报错。

## ctx 参数

函数或方法的第一个参数类型为 `context.Context`（参数名写成 `_` 也可以）时，生成的 handler 会把本次请求的 ctx 传给它。该参数不进入输入 struct 和 JSON Schema，不需要 `param:` 说明，也不算「参数无名」。传入的就是 handler 收到的 ctx：宿主在 `Mount` 外层放入的值、logid（`runtime.LogIDFromContext`）、调用人（`runtime.SubjectFromContext`）、请求头（`runtime.HeadersFromContext`）。本文档不对取消语义做承诺。

`context.Context` 出现在非第一个位置会导致生成失败。

## 方法工具

`mcp:tool` 也可写在导出命名类型的方法上，值接收者 `(t T)` 与指针接收者 `(t *T)` 均可，`T` 的底层类型不限。默认工具名为 `<包名>__<方法名 snake_case>`（不含类型名），`mcp:name` 仍然优先。方法工具绑定在宿主提供的实例上；不需要状态的工具请写成包级函数。

任一配置的包含方法工具时，`all_gen.go` 为每个接收者类型生成一个字段，字段名 `<PkgIdent>_<RecvType>`，类型统一为 `*<pkg>.<RecvType>`（值、指针接收者都一样），并生成 `NewRegistrar`；此时**不再生成** `RegisterAll`：

```go
// all_gen.go（生成）
type Impls struct {
	Greeter_Desk *src_greeter.Desk
}

func NewRegistrar(impls Impls) (runtime.Registrar, error)
```

可运行示例在 `example/greeter` 中定义接收者和带 ctx 的方法：

```go
type Desk struct{ Greeting string }

// mcp:tool
func (d *Desk) Welcome(ctx context.Context, name string) (string, error) { /* ... */ }
```

宿主在装配时交入实例：

```go
reg, err := tools.NewRegistrar(tools.Impls{
	Greeter_Desk: &greeter.Desk{Greeting: "Welcome"},
})
if err != nil { return err }
r := toolify.New(cfg, reg)
```

实例约定：

* 实例由宿主创建，也由宿主关闭（例如 `defer db.Close()`）；toolify 不创建、不关闭。
* 一个接收者类型对应一个实例，所有请求共用。
* 方法会被并发调用，实例上不要放按请求变化的可变状态。
* 字段为 nil 时 `NewRegistrar` 返回 error，如 `tools.Impls.Greeter_Desk 为 nil：工具 greeter__welcome 需要它`（工具名按源码顺序）。该检查与 `Enable` / `Match` 无关：即使用到它的工具都被过滤掉，实例仍然必填。

只有包级函数的包，其自身的 `<package>_gen.go` 不变。`RegisterAll` 仅在所有配置的包都没有方法工具时才照旧生成（与之前一致）；否则由 `NewRegistrar` 取代它。含方法工具的包，其 `Register_<Pkg>` 为每个接收者类型多一个 `*<pkg>.<RecvType>` 参数，按类型名排序。

## 生成期报错

下列写法在生成阶段直接报错，信息带 `file:line`，包级函数和方法一视同仁（报错中的英文关键短语如下）：

| 写法 | 报错包含 | 替代写法 |
| --- | --- | --- |
| 未导出的函数或方法 | `unexported function` | 导出它。 |
| 泛型函数 | `generic function` | 写一个非泛型的包装函数。 |
| 可变参数 | `variadic parameter` | 改成切片参数。 |
| 参数无名或为 `_`（首位 ctx 除外） | `unnamed parameter` | 给参数命名。 |
| 两个参数首字母大写或 snake_case 后字段名/JSON 名相同 | `parameter name collision` | 改参数名。 |
| `mcp:optional` 中的名字不是该函数的形参 | `mcp:optional: unknown parameter` | 按 Go 形参名填写。 |
| `mcp:output` 的值不是 `text` | `unsupported mcp:output` | 去掉标记或改为 `text`。 |
| `mcp:output=text` 的函数没有非 error 返回值 | `mcp:output=text requires a return value` | 去掉标记，或返回要输出的值。 |
| `context.Context` 不在第一位 | `context.Context must be the first parameter` | 移到第一个参数。 |
| 接收者类型未导出 | `unexported receiver type` | 导出该类型，或改成包级函数。 |
| 泛型接收者 | `generic receiver type` | 改用非泛型的包装类型。 |
| 配置的两个包包名相同 | `duplicate package name` | 重命名其中一个包；一次运行内包名必须唯一。 |
| 最终工具名重复（跨所有包，已计入 `mcp:name`） | `duplicate tool name` | 用 `mcp:name=` 重命名其中一个。 |
| 生成的标识符（handler、input 类型、`Register_<Pkg>`、`Impls` 字段）重复，例如函数 `Orders_Get` 与方法 `(*Orders).Get` | `generated identifier collision` | 重命名其中一个函数、方法或类型（或包名），使生成名不同。 |

## 返回值、error 和生成文件

wrapper 的 handler 直接调用源函数。返回值规则如下：

* 无返回值：结果为空；
* 一个非 `error` 返回值：按下文「值的输出形状」输出；
* 只有一个 `error` 返回值：成功结果为空，非 nil error 转为 MCP 工具错误；
* 两个返回值且第二个是 `error`：第一个值按「值的输出形状」输出；
* 多个返回值：包装为 map。命名返回值使用 snake_case 作为 key；未命名或 `_`
  使用 `result0`、`result1` 等。末位是 `error` 时不放入 map，非 nil error 转为
  MCP 工具错误；
* 两个或更多非 error 返回值也按上述 map 规则处理。

**值的输出形状。** 结果写入 structuredContent，同一份 JSON 也作为文本放进 `content`。
MCP 要求 structuredContent 必须是 JSON object，生成器按返回值的**静态类型**决定形状，
同一工具的形状不随数据变化：

| 返回类型 | structuredContent |
| --- | --- |
| struct 值 | 直接下发该对象 |
| `*struct` | 直接下发；nil 时下发该 struct 的零值 |
| map | 直接下发；nil 时下发 `{}` |
| 切片、数组、基本类型、interface | `{"result": <value>}` |
| 定义了 `MarshalJSON` / `MarshalText` 的类型（含 `time.Time`，按 `*T` 的方法集判断） | `{"result": <value>}` |

推荐工具返回具名 struct（带 json tag），例如 `SearchResult{Hits []SearchHit; Total int}`，
而不是裸的 `[]SearchHit`：输出就是该对象本身，没有 `result` 这一层；以后增加
`total`、`next_cursor` 等字段不破坏兼容；字段名也让模型更容易理解结果。

> 兼容性：v0.8.0 之前所有单个返回值都包成 `{"result": ...}`。返回 struct / `*struct` / map
> 的工具升级后 structuredContent 少了这一层，按 `structuredContent.result` 取值的调用方需要调整。

**返回字段说明（默认关闭）。** 在 mcp.toml 顶层写 `output_desc = true` 后，返回结构字段上的 `jsonschema:"..."` tag
会被渲染成一段紧凑说明，追加到工具 description 末尾，写法和入参的 `param:` 说明一致，由同一个库（jsonschema-go）解析：

```go
type Item struct {
	ID string `json:"id" jsonschema:"条目 ID"`
}
type SearchResult struct {
	Hits  []Item `json:"hits" jsonschema:"命中条目"`
	Last  Item   `json:"last" jsonschema:"最近一条"`
	Total int    `json:"total" jsonschema:"命中总数"`
}
```

渲染结果是 `… | 返回: {hits: [Item] 命中条目; last: Item 最近一条; total: integer 命中总数} | 其中 Item: {id: string 条目 ID}`。

* 逐层展开到底，没有深度上限。
* 在返回结构里被引用两次及以上的具名 struct 只展开一次。引用的地方只写类型名，定义按首次出现的顺序放在末尾的「其中」段；只被引用一次的照常内联。
* 默认不限制长度。宿主可以设置 `Config.OutputDescMaxRunes` 作为上限，超出时会截断并打一条 Warn。
* 整段没有任何字段说明时，不会追加；schema 推导失败时也不追加，同时打一条 Warn。
* tag 不能为空，也不能以「WORD=」开头，即第一个空白字符之前不能出现 `=`。这条规则是 jsonschema-go 定的，库把这种写法保留给将来的选项语法。中文说明里常常没有空格，例如 `1=无丢包` 会让整句命中这条规则。生成器在生成期就会报错，并定位到出问题的字段。改法是在 `=` 前加一个空格，或者换一种写法。
* 不声明 outputSchema，structuredContent 不受影响。用 `go run ./cmd/listtools` 可以查看最终的描述和字数。
* 默认关闭，因为它会明显增大 tools/list 的体积，占用调用方的上下文。开关在注册工具前读取一次，修改后需要重启。

生成的 handler 将业务 `error` 作为 MCP `CallToolResult` 的错误结果，而不是返回
协议级 error。生成代码还包括每个源包的 `Register_<Package>` 和总的
`all_gen.go`；注册时按 `RegisterOptions.Allow` 过滤工具，并把工具 labels 登记
到运行时注册表。

### 纯文本输出

标注 `mcp:output=text` 后，上述结构化包装改为由 `runtime.ToolJSONText` 输出纯文本
`content`：`string` 返回值原样输出，其他值（含多返回值打包成的 map）输出 2 空格
缩进的 JSON；不下发 structuredContent。非 nil error 仍转为 MCP 工具错误。适用于
需要逐字复刻既有服务文本输出的工具。MCP 协议中 `content` 是必填、structuredContent
是可选的，模型读取的也是 `content` 文本，因此纯文本输出对客户端完全兼容。

`mcp:output` 只接受 `text`；函数只返回 `error` 或无返回值时标注它会报错。

### 限制

生成器只处理带 `mcp:tool` 的函数声明和可被 `go/packages` 加载的 Go 包；包加载、
类型检查、模板格式化失败都会终止生成。它不生成业务校验、不为返回值生成
`outputSchema`，也不把任意 `interface{}` 自动猜成某个具体结构。函数签名、包名或
外部类型改变后应重新生成并编译检查。

## mcpgen.yaml 和生成命令

配置是 YAML，字段只有：

```yaml
output:
  dir: ./tools
packages:
  - example.com/your/module/greeter
```

`packages` 是要扫描的包路径列表；`output.dir` 是输出目录。配置路径由
`-config` 指定，默认是当前工作目录的 `mcpgen.yaml`。输出目录相对于配置文件所在
目录解析，再转为绝对路径；配置文件不存在、YAML 无法解析或任一包加载失败都会
退出。输出目录不存在时自动创建。

通常在包目录放置：

```go
//go:generate go run github.com/fzxbl/mcp-toolify/cmd/mcpgen -config ./mcpgen.yaml
```

随后运行 `go generate`。生成器会覆盖对应的 `<包名>_gen.go` 和
`all_gen.go`。项目约定生成物由消费者本地重新生成，不应入库；示例目录的生成
输出也由 `.gitignore` 忽略。

## cmd/listtools

`cmd/listtools` 使用示例工具的内存传输启动 MCP server，用于检查实际暴露的名称、
描述和 schema：

```bash
go run ./cmd/listtools
go run ./cmd/listtools -short
go run ./cmd/listtools -json
```

默认输出每个工具的名称、描述、input schema 和 output schema。`-short` 每行输出
工具名和最多 100 字节的首行描述，不输出 schema；截断时保持合法 UTF-8。`-json`
以缩进 JSON 输出完整工具列表（含 schema），并关闭 HTML 转义。两者同时指定时
`-json` 优先。

该命令还支持 `-enable`（逗号分隔的包白名单）、`-match`（label selector）、
`-grep`（工具名子串）以及 `-call <name> -args <json>`；`-match` 语法错误会
直接退出，空 selector 不过滤。
