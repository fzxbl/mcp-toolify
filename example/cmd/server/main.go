// Command server 是 mcp-toolify 的组装示例：基座 + spill（大结果落盘）。
//
// 别的插件按同样方式装：import 后按「外 → 内」的顺序各调一次 Install（推荐顺序见 README
// 的「插件顺序」一节）。本仓库另带 audit（审计）；配额、审批一类由使用方以外置 module
// 提供——任何插件都必须能从仓库外装进来，否则基座就给自带插件开了特例。
//
// 改了工具函数后重新生成 wrapper（生成物不入库，构建前现场生成）：
//
//	go generate ./example/...
//
// 运行（token 鉴权是强制的，因此必须给配置文件）：
//
//	go run ./example/cmd/server -addr :8011 -config ./example/conf/mcp.toml
//
// 试一次只读调用：
//
//	curl -sS localhost:8011 -H 'Authorization: Bearer replace-me-readonly' \
//	  -H 'Content-Type: application/json' \
//	  -H 'Accept: application/json, text/event-stream' \
//	  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call",
//	       "params":{"name":"greeter__greet","arguments":{"name":"world","excited":true}}}'
package main

import (
	"context"
	"flag"
	"log"

	toolify "github.com/fzxbl/mcp-toolify"
	"github.com/fzxbl/mcp-toolify/example/greeter"
	"github.com/fzxbl/mcp-toolify/example/tools"
	"github.com/fzxbl/mcp-toolify/plugins/spill"
	"github.com/fzxbl/mcp-toolify/runtime"
)

// build 装配基座与插件，返回可 Start / Handlers 的 Registry。
//
// **安装顺序就是洋葱链的进入顺序（外 → 内）**。spill 必须最内：它要看到工具返回的
// **原始**结果才能按真实大小判定是否落盘，外面还有插件改写结果时就判不准了。
//
// 装外置插件时的相对位置同样不是任意的（都是外置插件自己的文档该说清的事，这里给出
// 本仓库推荐的顺序）：审计最外——被后面任何插件拒掉的调用也要留下记录；阻塞式的二次
// 确认要在配额之外——还在等人确认的调用什么都没执行，不该已经占掉额度；配额在 spill
// 之外——额度扣在真正要执行的那一刻。
//
// 与 main 分开是为了让端到端冒烟测试能复用同一份装配——「示例能不能起来」这件事
// 只有真的装一遍才算验证过。
func build(cfg runtime.Config) (*runtime.Registry, error) {
	// Desk 是方法工具的接收者：实例由这里注入，漏填会在装配期报错。
	reg, err := tools.NewRegistrar(tools.Impls{
		Greeter_Desk: &greeter.Desk{Greeting: "Welcome"},
	})
	if err != nil {
		return nil, err
	}
	r := toolify.New(cfg, reg)
	for _, install := range []func(*runtime.Registry) error{
		spill.Install,
	} {
		if err := install(r); err != nil {
			return r, err
		}
	}
	return r, nil
}

func main() {
	addr := flag.String("addr", ":8011", "http listen addr")
	config := flag.String("config", "./example/conf/mcp.toml",
		"path to the TOML config (must contain [[tokens]])")
	self := flag.String("self-addr", "",
		"this replica's directly reachable host:port (replica identity), e.g. 10.1.2.3:8011")
	public := flag.String("public-base-url", "",
		"outward entry for links handed to callers, e.g. https://mcp.example.com "+
			"(defaults to http://<self-addr>)")
	flag.Parse()

	r, err := build(runtime.Config{Addr: *addr, ConfigPath: *config,
		SelfAddr: *self, PublicBaseURL: *public})
	if err != nil {
		log.Fatalf("装配插件失败: %v", err)
	}
	if err := r.Start(context.Background()); err != nil {
		log.Fatalf("mcp-toolify server exited: %v", err)
	}
}
