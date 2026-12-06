package confirm

import (
	"encoding/json"
	"fmt"

	"github.com/fzxbl/mcp-toolify/runtime"
)

// facts 合并调用的静态 label 与投影器给出的事实，返回用于规则匹配的判据集。
//
// 先拷一份静态 label（不写回 call.Labels），再调用该工具的投影器：投影结果覆盖同名键，
// 让运行期事实可以压过工具声明。投影器 panic 转成 error，由中间件按 on_error 处置。
func facts(call *runtime.Call) (map[string]string, error) {
	labels := make(map[string]string, len(call.Labels))
	for k, v := range call.Labels {
		labels[k] = v
	}
	pr, ok := LookupProjector(call.Tool)
	if !ok {
		return labels, nil
	}
	if pr == nil {
		return labels, fmt.Errorf("工具 %s 的投影器为 nil", call.Tool)
	}
	projected, err := project(pr, call.Args)
	if err != nil {
		return labels, err
	}
	// nil map 与「投影成功但无事实」等价，按判定失败走 on_error，避免依赖投影键的规则静默放行。
	if projected == nil {
		return labels, fmt.Errorf("工具 %s 的投影器返回 nil 事实", call.Tool)
	}
	for k, v := range projected {
		labels[k] = v
	}
	return labels, nil
}

// project 调投影器并把 panic 兜成 error：投影逻辑写错不该拖垮整个调用链。
func project(pr Projector, args json.RawMessage) (out map[string]string, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, fmt.Errorf("投影器 panic: %v", r)
		}
	}()
	return pr(args), nil
}
