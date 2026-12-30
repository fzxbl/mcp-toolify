package confirmclient

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const AuthorizationTool = "request_authorization"

// Authorizations belongs to one direct MCP server. Identify must apply the
// same trusted principal and allowlist checks as the operation itself.
// Supply both storage callbacks for shared storage or neither for memory.
// A zero TTL means revocation. Storage errors never fall back to local grants.
type Authorizations struct {
	Service  string
	Notice   string
	Timeout  time.Duration
	Identify func(context.Context, mcp.Meta) (token, id string)
	// A nil KnownTool disables per-tool grants (for aggregate API gateways).
	KnownTool func(string) bool
	Load      func(context.Context, string) ([]byte, error)
	Save      func(context.Context, string, []byte, time.Duration) error
	Log       func(context.Context, string)
	memory    sync.Map
}

type AuthorizationInput struct {
	Scope string `json:"scope" jsonschema:"tools 指定工具，global 当前服务全部工具，revoke 撤销本人的限时授权"`
	Tools []struct {
		Name    string `json:"name" jsonschema:"当前 MCP 服务注册的工具原名，不带客户端前缀"`
		Purpose string `json:"purpose" jsonschema:"一句话说明这个工具在任务中的用途"`
	} `json:"tools,omitempty" jsonschema:"scope 为 tools 时一次列全所需工具和用途，其余范围省略"`
}

func (a *Authorizations) Tool() *mcp.Tool {
	tool := &mcp.Tool{Name: AuthorizationTool, Title: "申请或撤销" + a.Service + "工具限时免确认授权",
		Description: "仅当用户明确要求授权自主执行、免去后续重复确认或撤销授权时调用。立即申请，无需先执行业务。"}
	if a.KnownTool == nil {
		tool.Description += "仅支持 global 授权本服务全部可用操作，或 revoke 撤销。不能按 API、地域或资源授权。"
		tool.InputSchema = map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"scope"},
			"properties": map[string]any{"scope": map[string]any{"type": "string", "enum": []string{"global", "revoke"}}},
		}
	} else {
		tool.Description += "优先用 tools 一次列出全部所需工具及各自用途。仅在用户明确要求全局授权时使用 global。"
	}
	tool.Description += "由本人在表单选择 1h、6h、12h、24h、3d、7d 或自定义整数小时，最长一个月。新授权替换旧授权。普通任务和定时任务均可复用。" + a.Notice
	return tool
}

func (in AuthorizationInput) prompt(known func(string) bool) (string, []string, error) {
	const notice = "\n不同参数和写操作均免确认。仅限本人当前令牌下的会话和定时任务。新授权替换原范围，原有权限和禁止规则仍生效。"
	if in.Scope != "tools" && len(in.Tools) != 0 {
		return "", nil, errors.New("仅 tools 范围可指定工具")
	}
	var names []string
	var message strings.Builder
	switch in.Scope {
	case "revoke":
		return "撤销本人在当前服务和令牌下的限时授权，恢复逐次确认。", nil, nil
	case "global":
		if known == nil {
			message.WriteString("全局授权仅覆盖本服务的全部可用操作，无法限定到某个 API。")
		} else {
			message.WriteString("全局授权覆盖本服务当前及以后接入的所有工具。其他服务不受影响。\n可以只授权部分工具。建议在对话中指定需要的工具。")
		}
	case "tools":
		if known == nil {
			return "", nil, errors.New("此服务仅支持 global 或 revoke，不能按工具授权")
		}
		if len(in.Tools) == 0 {
			return "", nil, errors.New("请列出工具及各自的用途")
		}
		message.WriteString("仅授权以下工具（用途由模型说明）")
		for _, tool := range in.Tools {
			name, purpose := tool.Name, strings.TrimSpace(tool.Purpose)
			if !known(name) || name == AuthorizationTool || slices.Contains(names, name) {
				return "", nil, fmt.Errorf("工具 %q 未注册、重复或不支持授权", name)
			}
			if purpose == "" || strings.IndexFunc(name+purpose, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
				return "", nil, errors.New("每个工具都需要单行用途说明")
			}
			names = append(names, name)
			fmt.Fprintf(&message, "\n• %s — %s", name, purpose)
			// Reject an oversized form instead of truncating the approved list.
			if message.Len()+len(notice) > 2048 {
				return "", nil, errors.New("授权清单过长，请精简用途说明")
			}
		}
	default:
		return "", nil, errors.New("scope 必须是 tools、global 或 revoke")
	}
	return message.String() + notice, names, nil
}

func (a *Authorizations) Request(ctx context.Context, req *mcp.CallToolRequest, in AuthorizationInput) (*mcp.CallToolResult, any, error) {
	if _, delegated := req.Params.Meta[MetaKey]; delegated || req.Session == nil {
		return nil, nil, errors.New("仅支持本人直接通过 MCP 会话授权")
	}
	token, id := a.Identify(ctx, req.Params.Meta)
	if !validPrincipal(token, id) {
		return nil, nil, errors.New("需要有确认权限的本人通过 MCP 会话授权")
	}
	message, names, err := in.prompt(a.KnownTool)
	if err != nil {
		return nil, nil, err
	}
	if in.Scope != "revoke" && a.Notice != "" {
		message += "\n" + a.Notice
	}
	message = a.Service + "\n" + message
	if len(message) > 2048 {
		return nil, nil, errors.New("授权清单过长，请精简用途说明")
	}
	name := "authorization_hours"
	now := time.Now()
	maxHours := int(monthLater(now).Sub(now) / time.Hour)
	field := map[string]any{"type": "integer", "title": "授权小时数", "minimum": 1, "maximum": maxHours,
		"description": "1h、6h、12h、24h、3d（72h）、7d（168h）或自定义整数小时，最长一个月。"}
	if in.Scope == "revoke" {
		name = "authorization_period"
		field = map[string]any{"type": "string", "enum": []string{"确认撤销"}}
	}
	ctx, cancel := context.WithTimeout(ctx, a.Timeout)
	defer cancel()
	answer, err := req.Session.Elicit(ctx, &mcp.ElicitParams{
		Mode: "form", Message: message,
		RequestedSchema: map[string]any{
			"type": "object", "required": []string{name},
			"properties": map[string]any{name: field},
		},
	})
	if err != nil || ctx.Err() != nil || answer == nil || answer.Action != "accept" || len(answer.Content) != 1 {
		return nil, nil, errors.New("未完成本人确认，授权未变更")
	}
	now = time.Now()
	grant := authorization{Tools: names, Global: in.Scope == "global", Issued: now}
	choice, _ := answer.Content[name].(string)
	result := "已撤销本服务的限时授权"
	if in.Scope == "revoke" {
		if choice != "确认撤销" {
			return nil, nil, errors.New("无效的撤销选择")
		}
	} else {
		// MCP decodes JSON numbers in ElicitResult.Content as float64.
		hours, ok := answer.Content[name].(float64)
		if !ok || hours < 1 || hours > float64(maxHours) || hours != float64(int(hours)) {
			return nil, nil, errors.New("授权小时数必须是有效的正整数")
		}
		grant.Until = now.Add(time.Duration(hours) * time.Hour)
		if grant.Until.After(monthLater(now)) {
			return nil, nil, errors.New("授权最长一个月，请重新选择期限")
		}
		choice = fmt.Sprintf("%d 小时", int(hours))
		result = fmt.Sprintf("已授权 %s，到期时间 %s（北京时间）", choice,
			grant.Until.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05"))
	}
	if err := a.replace(ctx, a.key(token, id), grant); err != nil {
		return nil, nil, errors.New("授权保存失败")
	}

	event := fmt.Sprintf("[mcp] confirm: service=%q requester=%q scope=%s tools=%q choice=%q",
		a.Service, id, in.Scope, names, choice)
	if a.Log != nil {
		a.Log(ctx, event)
	} else {
		slog.InfoContext(ctx, event)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: result}}}, nil, nil
}

// Same Beijing wall time next month, capped at its last day.
func monthLater(start time.Time) time.Time {
	t := start.In(time.FixedZone("CST", 8*3600))
	last := t.AddDate(0, 2, -t.Day())
	return last.AddDate(0, 0, min(0, t.Day()-last.Day()))
}

type authorization struct {
	Tools         []string
	Global        bool
	Issued, Until time.Time
}

func validPrincipal(token, id string) bool {
	return token != "" && id != "" && id != "system" && id != "unattributed" && id == strings.TrimSpace(id) && !strings.ContainsRune(id, 0)
}

// The raw bearer and requester must never be used as storage keys.
func (a *Authorizations) key(token, id string) string {
	raw, _ := json.Marshal([3]string{a.Service, token, id})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (a *Authorizations) replace(ctx context.Context, key string, grant authorization) error {
	if a.Load == nil && a.Save == nil {
		if grant.Until.IsZero() {
			a.memory.Delete(key)
		} else {
			a.memory.Store(key, &grant)
			time.AfterFunc(time.Until(grant.Until), func() { a.memory.CompareAndDelete(key, &grant) })
		}
		return nil
	}
	if a.Load == nil || a.Save == nil {
		return errors.New("incomplete authorization storage")
	}
	if grant.Until.IsZero() {
		return a.Save(ctx, key, nil, 0)
	}
	raw, err := json.Marshal(grant)
	if err != nil {
		return err
	}
	return a.Save(ctx, key, raw, grant.Until.Sub(grant.Issued))
}

// Allows checks only a previously admitted operation. Never use it in place
// of a login, policy check, signed delegation or authorization change.
func (a *Authorizations) Allows(ctx context.Context, token, id, tool string, entry ...string) bool {
	if a == nil || !validPrincipal(token, id) || tool == AuthorizationTool || ctx.Err() != nil {
		return false
	}
	key := a.key(token, id)
	var grant authorization
	if a.Load == nil {
		value, ok := a.memory.Load(key)
		if !ok {
			return false
		}
		grant = *value.(*authorization)
	} else {
		raw, err := a.Load(ctx, key)
		if err != nil || json.Unmarshal(raw, &grant) != nil {
			return false
		}
	}
	return ctx.Err() == nil && grant.allows(time.Now(), tool, entry...)
}

func (g authorization) allows(now time.Time, tool string, entry ...string) bool {
	if now.Before(g.Issued) || !now.Before(g.Until) || g.Until.After(monthLater(g.Issued)) {
		return false
	}
	return slices.Contains(g.Tools, tool) || (len(entry) == 1 && entry[0] != "" && slices.Contains(g.Tools, entry[0])) || g.Global
}
