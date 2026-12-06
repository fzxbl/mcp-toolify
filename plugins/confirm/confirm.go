// Package confirm 是二次确认插件：命中 [confirm] 选择器的 tools/call 在执行前，
// 阻塞等待发起人在飞书卡片上点「同意」，同意后才放行到下游。
//
// 使用方必须知道的几条：
//
//  1. fail closed：发卡失败、超时、拒绝、拿不到发起人身份，一律不执行。
//  2. Subject.ID 为空（基座默认不信任身份头）时无法确定向谁发卡，命中的调用一律拒绝。
//  3. 每次命中的调用恰好产生一条审计事件（单行 JSON，Info 级），事件里只有入参摘要
//     的哈希，没有入参原文。
//  4. 回调端点 /confirm/callback 是公开路由（飞书服务器不带 Bearer），多副本下按
//     确认 token 路由回发起调用的副本。
package confirm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/fzxbl/mcp-toolify/runtime"
)

// Name 是插件名，与 required_plugins 里的写法一致。
const Name = "confirm"

// confirmEvent 是一次确认的审计事件。不含入参原文，只含摘要哈希。
type confirmEvent struct {
	Token           string    `json:"token"`
	Requester       string    `json:"requester"`
	Operator        string    `json:"operator"`
	Tool            string    `json:"tool"`
	MatchedSelector string    `json:"matched_selector"`
	Decision        string    `json:"decision"`
	Replica         string    `json:"replica"`
	ParamDigest     string    `json:"param_digest"`
	RequestedAt     time.Time `json:"requested_at"`
	DecidedAt       time.Time `json:"decided_at"`
	Executed        bool      `json:"executed"`
	ExecError       string    `json:"exec_error,omitempty"`
}

func paramDigest(params json.RawMessage) string {
	sum := sha256.Sum256(params)
	return hex.EncodeToString(sum[:8])
}

// middleware 返回确认闸门。
func middleware(sec Section, c Confirmer, emit func(confirmEvent)) runtime.Middleware {
	return func(next runtime.Handler) runtime.Handler {
		return func(ctx context.Context, call *runtime.Call) (*runtime.Result, error) {
			if call.Method != "tools/call" {
				return next(ctx, call)
			}
			expr, ok := matchConfirm(sec, call.Labels)
			if !ok {
				return next(ctx, call)
			}
			requester := ""
			if call.Subject != nil {
				requester = call.Subject.ID
			}
			ev := confirmEvent{
				Requester:       requester,
				Tool:            call.Tool,
				MatchedSelector: expr,
				Replica:         runtime.SelfHostPort(),
				ParamDigest:     paramDigest(call.Args),
				RequestedAt:     time.Now(),
			}
			if requester == "" {
				ev.Decision = "rejected"
				ev.DecidedAt = time.Now()
				emit(ev)
				return runtime.DenyResult(call, Name, "需人工确认，但无法确定发起人身份"), nil
			}
			op := Operation{
				Tool:            call.Tool,
				MatchedSelector: expr,
				Requester:       requester,
				Replica:         ev.Replica,
				Labels:          call.Labels,
				Params:          call.Args,
			}
			d, err := c.Confirm(ctx, op)
			ev.Token, ev.Operator, ev.Decision, ev.DecidedAt = d.Token, d.Operator, d.Kind, d.DecidedAt
			if ev.DecidedAt.IsZero() {
				ev.DecidedAt = time.Now()
			}
			if !d.Approved {
				if ev.Decision == "" || ev.Decision == "approved" {
					ev.Decision = "rejected"
				}
				reason := "人工确认被拒绝"
				switch {
				case ev.Decision == "timeout":
					reason = "人工确认超时未处理"
				case err != nil:
					reason = "人工确认失败: " + err.Error()
				}
				emit(ev)
				return runtime.DenyResult(call, Name, reason), nil
			}
			res, nerr := next(ctx, call)
			ev.Executed = true
			switch {
			case nerr != nil:
				ev.ExecError = nerr.Error()
			case res != nil && res.Tool != nil && res.Tool.IsError:
				ev.ExecError = "tool returned isError"
			}
			emit(ev)
			return res, nerr
		}
	}
}

// Install 安装确认插件。
func Install(r *runtime.Registry) error {
	r.Named(Name)
	var cfg Config
	if err := r.Config(&cfg); err != nil {
		return fmt.Errorf("confirm 读配置: %w", err)
	}
	sec, err := cfg.Confirm.normalize()
	if err != nil {
		return fmt.Errorf("[confirm] 配置无效: %w", err)
	}
	w := newWaiters()
	fs := newFeishuClient(sec.appID, sec.appSecret)
	idType := sec.identityType
	confirmer := &feishuConfirmer{
		w:            w,
		identityType: idType,
		timeout:      sec.timeout,
		send: func(ctx context.Context, token string, op Operation) error {
			return fs.SendConfirmCard(ctx, idType, op.Requester, token, op, sec.ns)
		},
	}
	log := r.Logger()
	emit := func(ev confirmEvent) {
		b, err := json.Marshal(ev)
		if err != nil {
			log.Log(context.Background(), slog.LevelError, "[mcp] confirm: 审计事件序列化失败: "+err.Error())
			return
		}
		log.Log(context.Background(), slog.LevelInfo, "[mcp] confirm: "+string(b))
	}
	r.RoutePublic(routePattern, newCallbackHandler(w, sec.encryptKey, idType, sec.ns, sec.forwards))
	runtime.RegisterOwnerRoutedRoute(routePattern, tokenExtractor(sec.encryptKey))
	r.Use(middleware(sec, confirmer, emit))
	// build 期才校验：Install 时宿主还没注册工具，此刻查 LookupTool 全是假阴性。
	r.OnBuild(func() error {
		for _, name := range projectorNames() {
			if _, ok := runtime.LookupTool(name); !ok {
				return fmt.Errorf("%w: %s", ErrDanglingProjector, name)
			}
			if pr, ok := LookupProjector(name); !ok || pr == nil {
				return fmt.Errorf("%w: %s 的 projector 为 nil", ErrDanglingProjector, name)
			}
		}
		log.Log(context.Background(), slog.LevelInfo, fmt.Sprintf(
			"[mcp] confirm: rules=%d on_error=%s projectors=%d",
			len(sec.rules), sec.onError, len(projectorNames())))
		return nil
	})
	projectorSuffix := ""
	if n := len(projectorNames()); n > 0 {
		projectorSuffix = fmt.Sprintf(" projectors=%d", n)
	}
	log.Log(context.Background(), slog.LevelInfo, fmt.Sprintf(
		"[mcp] confirm: selectors=%d timeout=%s identity_type=%s%s 身份为空将一律拒绝",
		len(sec.selectors), sec.timeout, idType, projectorSuffix))
	return nil
}
