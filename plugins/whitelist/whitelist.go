// Package whitelist 是按人放行插件：命中 [whitelist].tools 选择器的 tools/call，
// 只有调用人（Subject.ID）在名单内才执行，其余直接拒绝，不调用下游。
//
// 只判断、无副作用，链上位置在 audit 之内、等待/副作用类策略（如 confirm）之外：
// audit → whitelist → confirm → spill。tools/list 不过滤：身份可能来自 tools/call 的
// _meta，列表阶段无法按人判断。
package whitelist

import (
	"context"

	"github.com/fzxbl/mcp-toolify/runtime"
)

// 拒绝时回给调用方的原因（DenyResult 会加上 "permission denied: " 前缀）。
const (
	ReasonNotInList  = "该工具仅限白名单用户调用"
	ReasonNoIdentity = "该工具仅限白名单用户调用，但无法确定调用人身份"
)

// middleware 返回白名单闸门：非 tools/call 与未命中 selector 的调用透传；
// 命中时空身份或名单外一律拒绝（fail-closed），名单内调用 next。
func middleware(sec Section) runtime.Middleware {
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
			case !sec.allowed(id):
				writeDenyMeta(call, matched, CauseNotInList)
				return runtime.DenyResult(call, Name, ReasonNotInList), nil
			}
			return next(ctx, call)
		}
	}
}
