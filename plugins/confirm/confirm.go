// Package confirm gates tools/call with MCP form elicitation on the calling session.
package confirm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/fzxbl/mcp-toolify/runtime"
)

// Name 是插件名，与 required_plugins 里的写法一致。
const Name = "confirm"

// confirmEvent 是一次确认的审计事件。不含入参原文，只含摘要哈希。
type confirmEvent struct {
	Token           string `json:"token"`
	Requester       string `json:"requester"`
	Operator        string `json:"operator"`
	Tool            string `json:"tool"`
	MatchedSelector string `json:"matched_selector"`
	// EnforcedBy 标识判据来源：config:<rule[N]|selector 原文> 为配置规则，on_error 为运行期判定失败兜底。
	EnforcedBy string `json:"enforced_by"`
	Rule       string `json:"rule,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Title      string `json:"title,omitempty"`
	// Purpose 是客户端 _meta.purpose 自述的调用目的（模型填写，未经校验）。
	Purpose     string    `json:"purpose,omitempty"`
	Decision    string    `json:"decision"`
	Replica     string    `json:"replica"`
	ParamDigest string    `json:"param_digest"`
	RequestedAt time.Time `json:"requested_at"`
	DecidedAt   time.Time `json:"decided_at"`
	Executed    bool      `json:"executed"`
	ExecError   string    `json:"exec_error,omitempty"`
}

func paramDigest(params json.RawMessage) string {
	sum := sha256.Sum256(params)
	return hex.EncodeToString(sum[:8])
}

// newEvent 造一条待填的审计事件，发起人身份可能为空（由调用方按需拒绝）。
func newEvent(call *runtime.Call) confirmEvent {
	requester := ""
	if call.Subject != nil {
		requester = call.Subject.ID
	}
	return confirmEvent{
		Requester:   requester,
		Tool:        call.Tool,
		Replica:     runtime.SelfHostPort(),
		ParamDigest: paramDigest(call.Args),
		Purpose:     call.Purpose(),
		RequestedAt: time.Now(),
	}
}

// denyEvent 填一条配置规则或兜底的拒绝事件并返回拒绝结果。
func denyEvent(call *runtime.Call, emit func(confirmEvent), ev confirmEvent, by, reason string) *runtime.Result {
	ev.Decision = "denied"
	ev.EnforcedBy = by
	ev.Reason = reason
	ev.DecidedAt = time.Now()
	emit(ev)
	return runtime.DenyResult(call, Name, reason)
}

func middleware(sec Section, grant func(id, tool string) bool, emitLog func(confirmEvent)) runtime.Middleware {
	return func(next runtime.Handler) runtime.Handler {
		return func(ctx context.Context, call *runtime.Call) (*runtime.Result, error) {
			if call.Method != "tools/call" {
				return next(ctx, call)
			}
			emit := func(ev confirmEvent) {
				writeMeta(call, ev)
				emitLog(ev)
			}
			delegation := runtime.DelegationFromContext(ctx)
			if (sec.InfraOnly && delegation == nil) || (delegation != nil && !delegation.Matches(call)) {
				return denyEvent(call, emit, newEvent(call), "delegation", "缺少有效的 A2A 委托"), nil
			}
			labels, summary, ferr := runtimeLabels(call)
			var hit *compiledRule
			if ferr == nil {
				hit, _ = sec.matchRules(labels)
			}
			// 投影失败且 on_error=deny：不请求确认，带失败原因直接拒绝。
			if ferr != nil && (sec.onError == ActionDeny || delegation != nil) {
				return denyEvent(call, emit, newEvent(call), "on_error", "判定失败: "+ferr.Error()), nil
			}
			// 规则命中 deny：不请求确认，也不调 next。
			if hit != nil && hit.action == ActionDeny {
				ev := newEvent(call)
				ev.MatchedSelector, ev.Rule, ev.Title = hit.raw, hit.raw, hit.renderTitle(labels)
				return denyEvent(call, emit, ev, "config:"+hit.origin, hit.reason), nil
			}
			// The tool always asks for a fresh decision itself, even under
			// a global grant or a catch-all confirmation rule.
			if call.Tool == runtime.AuthorizationTool {
				if delegation != nil || ferr != nil || call.Labels["plugin"] != Name {
					return denyEvent(call, emit, newEvent(call), "authorization", "仅支持直接请求授权"), nil
				}
				return next(ctx, call)
			}
			// 既没命中、投影也成功才放行；投影失败且 on_error=confirm 继续请求确认。
			// Never release an unclassified managed write if the server's
			// selector was accidentally omitted. Read decisions stay local.
			requireApproval := delegation != nil && (delegation.IsWrite() ||
				(delegation.IsManaged() && call.Labels["capability"] == "write"))
			if hit == nil && ferr == nil && !requireApproval {
				if delegation != nil {
					delegation.Permit()
				}
				return next(ctx, call)
			}
			ev := newEvent(call)

			switch {
			case hit == nil && delegation != nil:
				ev.EnforcedBy = "delegation:write"
			case ferr != nil:
				ev.EnforcedBy = "on_error"
				ev.Reason = "判定失败: " + ferr.Error()
			default:
				ev.EnforcedBy = "config:" + hit.origin
				ev.MatchedSelector, ev.Rule, ev.Title = hit.raw, hit.raw, hit.renderTitle(labels)
				ev.Reason = hit.reason
			}
			requester := ev.Requester
			if requester == "" {
				ev.Decision = "rejected"
				ev.DecidedAt = time.Now()
				emit(ev)
				return runtime.DenyResult(call, Name, "需人工确认，但无法确定发起人身份"), nil
			}
			// 白名单：需确认的调用（confirm 命中或 on_error=confirm），发起人不在名单内直接拒绝、不请求确认。
			// 不走 denyEvent：要保留命中规则的 reason，只把判据来源标成 allowlist。
			if !sec.requesterAllowed(requester) && (grant == nil || !grant(requester, call.Tool)) {
				ev.Decision = "denied"
				ev.EnforcedBy = "allowlist"
				ev.DecidedAt = time.Now()
				emit(ev)
				return runtime.DenyResult(call, Name, "需人工确认，但发起人不在确认白名单中"), nil
			}
			if delegation != nil {
				ev.Token = delegation.OperationID()
			}
			var err error
			// The compact entry comes from token admission, never request metadata.
			entry, _ := call.Meta["compact.entry"].(string)
			if delegation == nil && ferr == nil && sec.authorizations.Allows(ctx, call.Subject.Token, requester, call.Tool, entry) {
				ev.EnforcedBy = "authorization"
			} else {
				err = runtime.RequestApproval(ctx, sec.timeout, ev.prompt(call.Args, summary))
			}
			if err == nil && delegation != nil && !delegation.Matches(call) {
				err = errors.New("A2A 授权失效或执行参数已变更")
			}
			ev.DecidedAt = time.Now()
			if err != nil {
				ev.Decision = "rejected"
				msg := "人工确认被拒绝"
				if errors.Is(err, context.DeadlineExceeded) {
					ev.Decision, msg = "timeout", "人工确认超时未处理"
				} else if !errors.Is(err, runtime.ErrConfirmationDeclined) {
					msg = "人工确认失败: " + err.Error()
				}
				emit(ev)
				return runtime.DenyResult(call, Name, msg), nil
			}
			ev.Decision, ev.Operator = "approved", requester
			if delegation != nil {
				delegation.Permit()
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
	return InstallWithGrant(r, nil)
}

// InstallWithGrant supplements only the identity allowlist for an exact tool call.
func InstallWithGrant(r *runtime.Registry, grant func(id, tool string) bool) error {
	r.Named(Name)
	var cfg Config
	if err := r.Config(&cfg); err != nil {
		return fmt.Errorf("confirm 读配置: %w", err)
	}
	sec, err := cfg.Confirm.normalize()
	if err != nil {
		return fmt.Errorf("[confirm] 配置无效: %w", err)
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
	if !sec.InfraOnly {
		if err := sec.registerAuthorization(r); err != nil {
			return fmt.Errorf("confirm 授权存储: %w", err)
		}
	}
	r.Use(middleware(sec, grant, emit))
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
	log.Log(context.Background(), slog.LevelInfo, fmt.Sprintf(
		"[mcp] confirm: MCP elicitation timeout=%s projectors=%d allowlist=%s 身份为空将一律拒绝", sec.timeout, len(projectorNames()), allowlistLogValue(sec.allowlist)))
	if sec.allowlist != nil && len(sec.allowlist) == 0 {
		log.Log(context.Background(), slog.LevelWarn, "[mcp] confirm: 确认白名单为空，只有单独授权的发起人可以确认")
	}
	return nil
}

// allowlistLogValue 给启动日志用：未启用为 off，否则只给人数，不打印具体 ID。
func allowlistLogValue(m map[string]struct{}) string {
	if m == nil {
		return "off"
	}
	return strconv.Itoa(len(m))
}
