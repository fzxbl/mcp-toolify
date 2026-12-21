// Package whitelist 是按人放行插件：命中 [whitelist].tools 选择器的 tools/call，
// 只有调用人（Subject.ID）在名单内才执行，其余直接拒绝，不调用下游。
//
// 只判断、无副作用，链上位置在 audit 之内、等待/副作用类策略（如 confirm）之外：
// audit → whitelist → confirm → spill。tools/list 不过滤：身份可能来自 tools/call 的
// _meta，列表阶段无法按人判断。
package whitelist

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/fzxbl/mcp-toolify/runtime"
)

// Install 安装白名单插件。名单在此刻从环境变量读一次；改名单需重启进程。
func Install(r *runtime.Registry) error {
	return InstallWithGrant(r, nil)
}

// InstallWithGrant supplements only the identity allowlist for an exact tool call.
func InstallWithGrant(r *runtime.Registry, grant func(id, tool string) bool) error {
	r.Named(Name)
	var cfg Config
	if err := r.Config(&cfg); err != nil {
		return fmt.Errorf("whitelist 读配置: %w", err)
	}
	sec, err := cfg.Whitelist.normalize()
	if err != nil {
		return fmt.Errorf("[whitelist] 配置无效: %w", err)
	}
	r.Use(middleware(sec, grant))
	// 启动日志声明生效策略：只打人数，名单内容不进日志。
	log := r.Logger()
	log.Log(context.Background(), slog.LevelInfo,
		fmt.Sprintf("[mcp] whitelist: tools=%q users=%d", sec.exprs, len(sec.users)))
	if len(sec.users) == 0 {
		log.Log(context.Background(), slog.LevelWarn,
			"[mcp] whitelist: 名单为空，受控工具仅接受单独授权")
	}
	return nil
}

// 拒绝时回给调用方的原因（DenyResult 会加上 "permission denied: " 前缀）。
const (
	ReasonNotInList  = "该工具仅限白名单用户调用"
	ReasonNoIdentity = "该工具仅限白名单用户调用，但无法确定调用人身份"
)

// middleware 返回白名单闸门：非 tools/call 与未命中 selector 的调用透传；
// 命中时空身份或名单外一律拒绝（fail-closed），名单内调用 next。
func middleware(sec Section, grant func(id, tool string) bool) runtime.Middleware {
	return func(next runtime.Handler) runtime.Handler {
		return func(ctx context.Context, call *runtime.Call) (*runtime.Result, error) {
			if call.Method != "tools/call" {
				return next(ctx, call)
			}
			matched, ok := sec.firstMatch(call.Labels)
			if !ok {
				return next(ctx, call)
			}
			id := ""
			if call.Subject != nil {
				id = call.Subject.ID
			}
			switch {
			case id == "":
				writeDenyMeta(call, matched, CauseNoIdentity)
				return runtime.DenyResult(call, Name, ReasonNoIdentity), nil
			case !sec.allowed(id) && (grant == nil || !grant(id, call.Tool)):
				writeDenyMeta(call, matched, CauseNotInList)
				return runtime.DenyResult(call, Name, ReasonNotInList), nil
			}
			return next(ctx, call)
		}
	}
}
