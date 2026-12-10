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
	// 以下为发卡时塞进按钮 value 的操作详情，飞书回调原样回传，供点击后重建「原卡内容 + 状态」。
	Tool      string `json:"tool"`
	Rule      string `json:"rule"`
	Requester string `json:"requester"`
	Params    string `json:"params"`
	// Reason/Title 为发卡时的命中理由与渲染标题，点击后用于原样重建结果卡。
	Reason string `json:"reason"`
	Title  string `json:"title"`
	// Summary 为发卡时投影器给出的展示文本；旧卡没有该字段，回落 Params。
	Summary string `json:"summary"`
	// Purpose 为发卡时的调用目的；旧卡没有该字段，结果卡不展示。
	Purpose string `json:"purpose"`
	// Ns 为发卡 Pod 所属命名空间，仅用于回调路由，本地决策不依赖。
	Ns string `json:"ns"`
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
	Encrypt   string `json:"encrypt"` // 加密模式下整个 body 为 {"encrypt":...}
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

// decodePayload 解出回调明文：若 body 是 {"encrypt":...} 则用 encryptKey 解密后解析，
// 否则直接解析。encrypted 标明是否为加密信封（供防伪造判定）；
// plain 为明文 JSON：加密信封时是解密结果，否则就是 raw。
func decodePayload(raw []byte, encryptKey string) (p callbackPayload, plain []byte, encrypted bool, err error) {
	var env callbackPayload
	if err = json.Unmarshal(raw, &env); err != nil {
		return
	}
	if env.Encrypt == "" {
		return env, raw, false, nil
	}
	dec, derr := feishuDecrypt(env.Encrypt, encryptKey)
	if derr != nil {
		return p, nil, true, derr
	}
	if err = json.Unmarshal([]byte(dec), &p); err != nil {
		return p, nil, true, err
	}
	return p, []byte(dec), true, nil
}

// tokenExtractor 返回 owner 路由的 token 提取器：解析按钮 token（加密时先用 encryptKey 解密），
// 不验签、不决策，并复位 r.Body 以便反向代理把完整 body 转给 owner 副本。
func tokenExtractor(encryptKey string) func(*http.Request) string {
	return func(r *http.Request) string {
		if r.Body == nil {
			return ""
		}
		raw, _ := io.ReadAll(io.LimitReader(r.Body, maxCallbackBody))
		r.Body = io.NopCloser(bytes.NewReader(raw))
		p, _, _, err := decodePayload(raw, encryptKey)
		if err != nil {
			return ""
		}
		return p.value().Token
	}
}

// newCallbackHandler 处理飞书卡片回调（事件订阅 card.action.trigger，schema 2.0）。
// 加密模式：body 为 {"encrypt:...}，带 X-Lark-Signature。流程：验签（有签名则校验，对原始 body）→
// 解密得明文 → url_verification 回显 challenge → 否则防伪造（既非加密又无签名的 card action 拒绝）→
// 按 2.0 字段解析放行。验签失败、解密失败、取不到 token/operator 一律不放行；不在此发审计。
func newCallbackHandler(w *waiters, encryptKey, identityType, selfNs string, forwards map[string]forwardTarget) http.Handler {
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
		sig := r.Header.Get("X-Lark-Signature")
		if sig != "" && !verifyCardSignature(
			r.Header.Get("X-Lark-Request-Timestamp"),
			r.Header.Get("X-Lark-Request-Nonce"),
			encryptKey, string(raw), sig) {
			http.Error(rw, "invalid signature", http.StatusUnauthorized)
			return
		}
		p, plain, encrypted, err := decodePayload(raw, encryptKey)
		if err != nil {
			// 含 encrypt 却解密失败 → 视为无效（密钥不符/伪造），不放行。
			http.Error(rw, "bad request", http.StatusBadRequest)
			return
		}
		if p.Challenge != "" && (p.Type == "url_verification" || p.Type == "") {
			rw.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rw).Encode(map[string]string{"challenge": p.Challenge})
			return
		}
		// 防伪造：card action 必须「加密（能用我们的 key 解出）」或「带已验签名」其一，否则拒绝。
		if !encrypted && sig == "" {
			http.Error(rw, "unauthenticated card action", http.StatusBadRequest)
			return
		}
		// 已鉴权的回调若属于其它命名空间，原样反代给对应 upstream（带标记头防环路）。
		if r.Header.Get(forwardedHeader) == "" {
			if ns := p.value().Ns; ns != "" && ns != selfNs {
				if t, ok := forwards[ns]; ok {
					if t.mode == forwardModePlaintext {
						forwardPlaintext(rw, ns, t.upstream, plain)
					} else {
						forwardToUpstream(rw, r, t.upstream, raw)
					}
					return
				}
			}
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
		// 回传新卡片：保留原卡内容（来自 val 回传的操作详情）、底部按钮换成状态文字，飞书据此原地替换。
		body, err := cardCallbackResponse(kind, buildDecidedCard(kind, val))
		if err != nil {
			// 回执卡片序列化失败不该发生；决策已投递、不影响放行，退回空响应即可。
			_, _ = rw.Write([]byte("{}"))
			return
		}
		_, _ = rw.Write(body)
	})
}
