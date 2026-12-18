// Package confirm 是二次确认插件：命中 [confirm] 选择器的 tools/call 在执行前，
// 阻塞等待发起人在飞书卡片上点「同意」，同意后才放行到下游。
//
// 使用方必须知道的几条：
//
//  1. fail closed：发卡失败、超时、拒绝、拿不到发起人身份，一律不执行。
//  2. Subject.ID 为空（基座默认不信任身份头）时无法确定向谁发卡，命中的调用一律拒绝。
//     配了 allow_requesters_env 时，发起人不在白名单内同样直接拒绝、不发卡。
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
	"strconv"
	"strings"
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

// middleware 返回确认闸门：先合并静态 label 与调用期 label，再按规则表求值。
// deny 命中直接拒绝；确认命中发卡；投影失败按 on_error 兜底（deny 拒绝，confirm 仍发卡并说明原因）。
// 发卡前若启用了白名单，发起人不在名单内直接拒绝。
//
// 每次决定都经 emit：先把事件字段写进 call.Meta（供外层 audit 记录），再输出 confirm 自己的日志行。
func middleware(sec Section, c Confirmer, emitLog func(confirmEvent)) runtime.Middleware {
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
			// 投影失败且 on_error=deny：不发卡，带失败原因直接拒绝。
			if ferr != nil && (sec.onError == ActionDeny || delegation != nil) {
				return denyEvent(call, emit, newEvent(call), "on_error", "判定失败: "+ferr.Error()), nil
			}
			// 规则命中 deny：不发卡，也不调 next。
			if hit != nil && hit.action == ActionDeny {
				ev := newEvent(call)
				ev.MatchedSelector, ev.Rule, ev.Title = hit.raw, hit.raw, hit.renderTitle(labels)
				return denyEvent(call, emit, ev, "config:"+hit.origin, hit.reason), nil
			}
			// 既没命中、投影也成功才放行；投影失败且 on_error=confirm 继续走卡。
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
			reason, title := "", ""
			switch {
			case hit == nil && delegation != nil:
				ev.EnforcedBy = "delegation:write"
			case ferr != nil:
				ev.EnforcedBy = "on_error"
				reason = "判定失败: " + ferr.Error()
			default:
				ev.EnforcedBy = "config:" + hit.origin
				ev.MatchedSelector, ev.Rule, ev.Title = hit.raw, hit.raw, hit.renderTitle(labels)
				reason, title = hit.reason, ev.Title
			}
			ev.Reason = reason
			requester := ev.Requester
			if requester == "" {
				ev.Decision = "rejected"
				ev.DecidedAt = time.Now()
				emit(ev)
				return runtime.DenyResult(call, Name, "需人工确认，但无法确定发起人身份"), nil
			}
			// 白名单：要发卡的调用（confirm 命中或 on_error=confirm），发起人不在名单内直接拒绝、不发卡。
			// 不走 denyEvent：要保留命中规则的 reason，只把判据来源标成 allowlist。
			if !sec.requesterAllowed(requester) {
				ev.Decision = "denied"
				ev.EnforcedBy = "allowlist"
				ev.DecidedAt = time.Now()
				emit(ev)
				return runtime.DenyResult(call, Name, "需人工确认，但发起人不在确认白名单中"), nil
			}
			recipient := requester
			if key := sec.RecipientMetaKey; delegation == nil && key != "" {
				key = strings.ReplaceAll(key, "{identity_type}", sec.identityType)
				recipient, _ = call.RequestMeta[key].(string)
				if !call.TrustedMetaIdentity || strings.TrimSpace(recipient) == "" || recipient != strings.TrimSpace(recipient) {
					ev.Decision, ev.DecidedAt = "rejected", time.Now()
					emit(ev)
					return runtime.DenyResult(call, Name, "需人工确认，但缺少可信的飞书接收人身份"), nil
				}
			}
			op := Operation{
				Recipient:       recipient,
				Tool:            call.Tool,
				MatchedSelector: ev.MatchedSelector,
				Requester:       requester,
				Replica:         ev.Replica,
				Labels:          labels,
				Params:          call.Args,
				Rule:            ev.Rule,
				Reason:          reason,
				Title:           title,
				Summary:         summary,
				Purpose:         ev.Purpose,
			}
			backend := c
			if delegation != nil {
				backend = delegatedConfirmer{call: call, timeout: sec.timeout}
			}
			d, err := backend.Confirm(ctx, op)
			ev.Token, ev.Operator, ev.Decision, ev.DecidedAt = d.Token, d.Operator, d.Kind, d.DecidedAt
			if ev.DecidedAt.IsZero() {
				ev.DecidedAt = time.Now()
			}
			if !d.Approved {
				if ev.Decision == "" || ev.Decision == "approved" {
					ev.Decision = "rejected"
				}
				denyMsg := "人工确认被拒绝"
				switch {
				case ev.Decision == "timeout":
					denyMsg = "人工确认超时未处理"
				case err != nil:
					denyMsg = "人工确认失败: " + err.Error()
				}
				emit(ev)
				return runtime.DenyResult(call, Name, denyMsg), nil
			}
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
	r.Named(Name)
	var cfg Config
	if err := r.Config(&cfg); err != nil {
		return fmt.Errorf("confirm 读配置: %w", err)
	}
	sec, err := cfg.Confirm.normalize()
	if err != nil {
		return fmt.Errorf("[confirm] 配置无效: %w", err)
	}
	var confirmer Confirmer
	if !sec.InfraOnly {
		w := newWaiters()
		fs := newFeishuClient(sec.appID, sec.appSecret)
		idType := sec.identityType
		confirmer = &feishuConfirmer{
			w:            w,
			identityType: idType,
			timeout:      sec.timeout,
			send: func(ctx context.Context, token string, op Operation) error {
				return fs.SendConfirmCard(ctx, idType, op.Recipient, token, op, sec.ns)
			},
		}
		r.RoutePublic(routePattern, newCallbackHandler(w, sec.encryptKey, idType, sec.ns, sec.forwards))
		runtime.RegisterOwnerRoutedRoute(routePattern, tokenExtractor(sec.encryptKey))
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
		"[mcp] confirm: selectors=%d timeout=%s identity_type=%s%s allowlist=%s 身份为空将一律拒绝",
		len(sec.selectors), sec.timeout, sec.identityType, projectorSuffix, allowlistLogValue(sec.allowlist)))
	if sec.allowlist != nil && len(sec.allowlist) == 0 {
		log.Log(context.Background(), slog.LevelWarn, "[mcp] confirm: 确认白名单为空，命中 confirm 的调用将全部拒绝")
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
