package confirm

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

const (
	routePattern    = "/confirm/callback"
	maxCallbackBody = 1 << 20
	actionApprove   = "approve"
	actionReject    = "reject"
	identityOpenID  = "open_id"
	identityUserID  = "user_id"
	identityUnionID = "union_id"
)

type operatorIDs struct {
	OpenID  string `json:"open_id"`
	UserID  string `json:"user_id"`
	UnionID string `json:"union_id"`
}

func (o operatorIDs) pick(identityType string) string {
	switch identityType {
	case identityUserID:
		return o.UserID
	case identityUnionID:
		return o.UnionID
	default:
		return o.OpenID
	}
}

type callbackAction struct {
	Value json.RawMessage `json:"value"`
}

type callbackValue struct {
	Action string `json:"action"`
	Token  string `json:"token"`
}

// parse 读取按钮 value，可能是 JSON 对象，也可能是 JSON 编码的字符串。
func (a callbackAction) parse() (v callbackValue) {
	if len(a.Value) == 0 {
		return
	}
	if json.Unmarshal(a.Value, &v) == nil && (v.Action != "" || v.Token != "") {
		return
	}
	var s string
	if json.Unmarshal(a.Value, &s) == nil {
		_ = json.Unmarshal([]byte(s), &v)
	}
	return
}

type callbackPayload struct {
	Type      string `json:"type"`
	Challenge string `json:"challenge"`
	operatorIDs
	Operator operatorIDs    `json:"operator"`
	Action   callbackAction `json:"action"`
	Event    struct {
		operatorIDs
		Operator operatorIDs    `json:"operator"`
		Action   callbackAction `json:"action"`
	} `json:"event"`
}

func (p callbackPayload) value() callbackValue {
	if v := p.Action.parse(); v.Token != "" {
		return v
	}
	return p.Event.Action.parse()
}

func (p callbackPayload) operator(identityType string) string {
	for _, id := range []string{
		p.Operator.pick(identityType),
		p.operatorIDs.pick(identityType),
		p.Event.Operator.pick(identityType),
		p.Event.operatorIDs.pick(identityType),
	} {
		if id != "" {
			return id
		}
	}
	return ""
}

// tokenFromCallbackBody 是 owner 路由的 token 提取器：只解析按钮 token，
// 不验签、不决策，并复位 r.Body 以便反向代理把完整 body 转给 owner 副本。
func tokenFromCallbackBody(r *http.Request) string {
	if r.Body == nil {
		return ""
	}
	raw, _ := io.ReadAll(io.LimitReader(r.Body, maxCallbackBody))
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var p callbackPayload
	if json.Unmarshal(raw, &p) != nil {
		return ""
	}
	return p.value().Token
}

// newCallbackHandler 处理飞书卡片回调。验签失败、token 未知或动作无法识别时
// 一律不放行；点击人不是发起人时按拒绝投递。不在此发审计。
func newCallbackHandler(w *waiters, encryptKey, identityType string) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxCallbackBody))
		if err != nil {
			http.Error(rw, "bad request", http.StatusBadRequest)
			return
		}
		var p callbackPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			http.Error(rw, "bad request", http.StatusBadRequest)
			return
		}
		if p.Challenge != "" && (p.Type == "url_verification" || p.Type == "") {
			rw.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rw).Encode(map[string]string{"challenge": p.Challenge})
			return
		}
		if !verifyCardSignature(
			r.Header.Get("X-Lark-Request-Timestamp"),
			r.Header.Get("X-Lark-Request-Nonce"),
			encryptKey, string(raw),
			r.Header.Get("X-Lark-Signature")) {
			http.Error(rw, "invalid signature", http.StatusUnauthorized)
			return
		}
		val := p.value()
		if val.Token == "" || (val.Action != actionApprove && val.Action != actionReject) {
			http.Error(rw, "bad request", http.StatusBadRequest)
			return
		}
		operator := p.operator(identityType)
		requester, ok := w.resolve(val.Token)
		approved := ok && val.Action == actionApprove && operator != "" && operator == requester
		kind := "rejected"
		if approved {
			kind = "approved"
		}
		// 以 deliver 的实际结果为准：resolve 命中后、deliver 执行前若发生超时 cancel，
		// deliver 返回 false（决策未落），此时卡片必须显示「已超时」，不能谎报已同意/已拒绝。
		landed := ok && w.deliver(val.Token, Decision{Approved: approved, Operator: operator, Kind: kind, Token: val.Token, DecidedAt: time.Now()})
		if !landed {
			kind = "expired"
		}
		rw.Header().Set("Content-Type", "application/json")
		// 回传新卡片，飞书据此把被点击的卡片原地替换为无按钮的状态卡。
		body, err := cardCallbackResponse(kind, buildResultCard(kind, operator))
		if err != nil {
			// 回执卡片序列化失败不该发生；决策已投递、不影响放行，退回空响应即可。
			_, _ = rw.Write([]byte("{}"))
			return
		}
		_, _ = rw.Write(body)
	})
}
