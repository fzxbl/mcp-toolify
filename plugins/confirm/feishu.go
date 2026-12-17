package confirm

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	feishuDefaultBaseURL   = "https://open.feishu.cn"
	feishuParamsSummaryMax = 500
	// feishuSummaryMax 是投影展示文本的字节上限；展示与按钮 value 共用同一份截断结果。
	feishuSummaryMax = 2000
	redactedMask     = "***"
)

// Operation 描述待确认的一次工具调用。
type Operation struct {
	Tool, MatchedSelector, Requester, Replica string
	Recipient                                 string // Feishu delivery and callback identity, not the audit principal.
	Labels                                    map[string]string
	Params                                    json.RawMessage
	// Rule 是命中的规则原文，Reason 是命中原因，Title 是渲染后的卡片标题；投影失败走兜底时 Rule 为空。
	Rule, Reason, Title string
	// Summary 是投影器给出的卡片展示文本，非空时替换「参数」行；投影失败或未提供时为空。
	Summary string
	// Purpose 是客户端 _meta.purpose 自述的调用目的（模型填写、未经校验），供审批人参考；空则卡片不展示。
	Purpose string
}

// feishuClient 是仅依赖标准库的最小飞书客户端，缓存 tenant_access_token。
type feishuClient struct {
	appID, appSecret string
	baseURL          string
	http             *http.Client

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

func newFeishuClient(appID, appSecret string) *feishuClient {
	return &feishuClient{
		appID:     appID,
		appSecret: appSecret,
		baseURL:   feishuDefaultBaseURL,
		http:      &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *feishuClient) doJSON(ctx context.Context, path, bearer string, payload, out interface{}) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		log.Printf("feishu_transport_failed path=%q error_type=%T", path, err)
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	// Do not log response bodies: they may contain credentials or card contents.
	var status struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(body, &status); err != nil || resp.StatusCode/100 != 2 || status.Code != 0 {
		log.Printf("feishu_request_failed path=%q http=%d code=%d log_id=%.128q", path, resp.StatusCode, status.Code, resp.Header.Get("X-Tt-Logid"))
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("feishu %s: http %d code %d", path, resp.StatusCode, status.Code)
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("feishu %s: code %d", path, status.Code)
	}
	return json.Unmarshal(body, out)
}

func (c *feishuClient) tenantToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Before(c.expiresAt) {
		return c.token, nil
	}
	var res struct {
		Token  string `json:"tenant_access_token"`
		Expire int    `json:"expire"`
	}
	err := c.doJSON(ctx, "/open-apis/auth/v3/tenant_access_token/internal", "",
		map[string]string{"app_id": c.appID, "app_secret": c.appSecret}, &res)
	if err != nil {
		return "", err
	}
	if res.Token == "" {
		return "", fmt.Errorf("feishu tenant_access_token: missing token")
	}
	// 提前 60 秒过期，避免边界时刻使用失效 token。
	ttl := time.Duration(res.Expire)*time.Second - 60*time.Second
	if ttl < 0 {
		ttl = 0
	}
	c.token = res.Token
	c.expiresAt = time.Now().Add(ttl)
	return c.token, nil
}

var (
	sensitiveKeyRe = regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|credential|private[_-]?key|api[_-]?key|access[_-]?key|\bsk\b|\bak\b|_sk$|_ak$|authorization)`)
	// 火山/阿里/AWS 风格 AK，以及 Bearer/长 base64 形态的值。
	sensitiveValueRe = regexp.MustCompile(`(?:AKLT|AKIA|LTAI|AKID)[A-Za-z0-9+/=_-]{8,}|(?i:bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
)

func redactValue(v interface{}) interface{} {
	switch t := v.(type) {
	case map[string]interface{}:
		for k, val := range t {
			if sensitiveKeyRe.MatchString(k) {
				t[k] = redactedMask
			} else {
				t[k] = redactValue(val)
			}
		}
		return t
	case []interface{}:
		for i := range t {
			t[i] = redactValue(t[i])
		}
		return t
	case string:
		return sensitiveValueRe.ReplaceAllString(t, redactedMask)
	}
	return v
}

// truncateBytes 按字节上限截断并保持 UTF-8 完整，超限时追加省略号。
func truncateBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// paramsSummary 返回脱敏并截断后的参数摘要；空参数返回占位符。
func paramsSummary(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" || string(trimmed) == "{}" {
		return "(无)"
	}
	var v interface{}
	var text string
	if err := json.Unmarshal(trimmed, &v); err != nil {
		text = sensitiveValueRe.ReplaceAllString(string(trimmed), redactedMask)
	} else {
		b, err := json.Marshal(redactValue(v))
		if err != nil {
			return "(无法展示)"
		}
		text = string(b)
	}
	return truncateBytes(text, feishuParamsSummaryMax)
}

// confirmCardTitle 是确认卡与结果卡的默认标题。
const confirmCardTitle = "操作确认"

const (
	// confirmTitleMax / confirmReasonMax 是标题与理由的展示上限：标题来自规则模板渲染，
	// 理由取自配置原文，二者都可能过长，超限截断避免撑爆卡片。
	confirmTitleMax  = 120
	confirmReasonMax = 300
	// confirmPurposeMax 是调用目的的展示上限（字节）：来自模型，可能很长。
	confirmPurposeMax = 300
)

// clipTitle 去空白并截断标题，header 与按钮 value 共用，保证两处一致。
func clipTitle(title string) string { return truncateBytes(strings.TrimSpace(title), confirmTitleMax) }

// clipReason 去空白并截断理由，正文与按钮 value 共用，保证两处一致。
func clipReason(reason string) string {
	return truncateBytes(strings.TrimSpace(reason), confirmReasonMax)
}

// clipPurpose 去空白并截断调用目的，正文与按钮 value 共用，保证两处一致。
func clipPurpose(purpose string) string {
	return truncateBytes(strings.TrimSpace(purpose), confirmPurposeMax)
}

// cardTitle 返回卡片标题：规则渲染出的标题非空时用渲染结果；
// 为空（未配置标题或渲染失败）时退回「工具名 / 命中规则原文」，两者都空才回落常量标题，发卡不被阻断。
func cardTitle(op Operation) string {
	if t := clipTitle(op.Title); t != "" {
		return t
	}
	var parts []string
	for _, p := range []string{strings.TrimSpace(op.Tool), strings.TrimSpace(op.Rule)} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return confirmCardTitle
	}
	return truncateBytes(strings.Join(parts, " / "), confirmTitleMax)
}

// cardHeader 构造卡片标题栏，title 决定标题文字，template 决定配色（red 待确认 / green 已同意 / grey 已超时 等）。
func cardHeader(template, title string) map[string]interface{} {
	return map[string]interface{}{
		"title":    map[string]interface{}{"tag": "plain_text", "content": title},
		"template": template,
	}
}

// clipSummary 去空白并截断投影展示文本，正文与按钮 value 共用，保证两处一致。不做脱敏。
func clipSummary(s string) string { return truncateBytes(strings.TrimSpace(s), feishuSummaryMax) }

// confirmBodyElements 渲染操作详情（工具/命中规则/发起人 + 可选理由 + 操作或参数），发卡与结果卡共用，保证点击后卡片内容不变。
// summary 非空时展示「操作: <summary>」（投影器给出的原文，不脱敏），否则展示「参数: <params>」（入参 JSON 脱敏摘要）。
// 理由非空时在参数前插一行「理由」，空则整行省略。理由取自运维配置原文、不走模板，
// 落在 lark_md 里，其中的 markdown 字符会被解析；若日后 reason 也支持模板，需在此转义。
// 操作/参数行用 plain_text，避免入参里的 lark_md/@ 标记被解析。
// 调用目的非空时在操作/参数行前单独一行「调用目的」，同样用 plain_text：它由模型填写，
// 不能让其中的 markdown 冒充卡片上的其它字段。空则整行省略。
func confirmBodyElements(tool, rule, requester, params, summary, reason, purpose string) []interface{} {
	var b strings.Builder
	fmt.Fprintf(&b, "**工具**: %s\n**命中规则**: %s\n**发起人**: %s", tool, rule, requester)
	if r := clipReason(reason); r != "" {
		fmt.Fprintf(&b, "\n**理由：** %s", r)
	}
	detail := "参数: " + params
	if summary != "" {
		detail = "操作: " + summary
	}
	els := []interface{}{
		map[string]interface{}{"tag": "div", "text": map[string]interface{}{"tag": "lark_md", "content": b.String()}},
	}
	if p := clipPurpose(purpose); p != "" {
		els = append(els, map[string]interface{}{"tag": "div", "text": map[string]interface{}{"tag": "plain_text", "content": "调用目的（模型自述）: " + p}})
	}
	return append(els, map[string]interface{}{"tag": "div", "text": map[string]interface{}{"tag": "plain_text", "content": detail}})
}

func buildConfirmCard(token string, op Operation, ns string) map[string]interface{} {
	params := paramsSummary(op.Params)
	summary := clipSummary(op.Summary)
	button := func(text, typ, choice string) map[string]interface{} {
		value := map[string]interface{}{
			"token": token, "action": choice,
			"tool": op.Tool, "rule": op.MatchedSelector, "requester": op.Requester, "params": params,
		}
		// 理由与渲染标题一并回传，点击后结果卡才能原样保留上下文；与展示侧同做去空白/截断。
		if r := clipReason(op.Reason); r != "" {
			value["reason"] = r
		}
		if ttl := clipTitle(op.Title); ttl != "" {
			value["title"] = ttl
		}
		if p := clipPurpose(op.Purpose); p != "" {
			value["purpose"] = p
		}
		if summary != "" {
			value["summary"] = summary // params 仍保留：滚动升级期间旧副本只认 params
		}
		if ns != "" {
			value["ns"] = ns // 供回调按 ns 路由到发卡 Pod；为空时与旧卡字节一致
		}
		return map[string]interface{}{
			"tag":  "button",
			"text": map[string]interface{}{"tag": "plain_text", "content": text},
			"type": typ,
			// value 携带 token/选择 + 操作详情；飞书回调会原样回传，供点击后重建「原卡内容 + 状态行」。
			"value": value,
		}
	}
	els := append(confirmBodyElements(op.Tool, op.MatchedSelector, op.Requester, params, summary, op.Reason, op.Purpose),
		map[string]interface{}{"tag": "action", "actions": []interface{}{
			button("同意", "primary", "approve"),
			button("拒绝", "danger", "reject"),
		}})
	return map[string]interface{}{
		"config":   map[string]interface{}{"update_multi": true},
		"header":   cardHeader("red", cardTitle(op)),
		"elements": els,
	}
}

// SendConfirmCard 向接收者发送带同意/拒绝按钮的交互卡片，按钮 value 携带 token 与选择。
func (c *feishuClient) SendConfirmCard(ctx context.Context, receiveIDType, receiveID, token string, op Operation, ns string) error {
	tat, err := c.tenantToken(ctx)
	if err != nil {
		return err
	}
	content, err := json.Marshal(buildConfirmCard(token, op, ns))
	if err != nil {
		return err
	}
	var res struct{}
	path := "/open-apis/im/v1/messages?receive_id_type=" + receiveIDType
	err = c.doJSON(ctx, path, tat, map[string]string{
		"receive_id": receiveID,
		"msg_type":   "interactive",
		"content":    string(content),
	}, &res)
	if err != nil {
		return err
	}
	return nil
}

// feishuDecrypt 解飞书加密回调的 {"encrypt":...}：base64 解码后 key=sha256(encryptKey) 的
// AES-256-CBC，前 16 字节为 IV，其余密文须为块整数倍，末尾 PKCS7 填充。返回明文 JSON。
func feishuDecrypt(encrypt, key string) (string, error) {
	buf, err := base64.StdEncoding.DecodeString(encrypt)
	if err != nil {
		return "", fmt.Errorf("base64 解码: %w", err)
	}
	if len(buf) <= aes.BlockSize || (len(buf)-aes.BlockSize)%aes.BlockSize != 0 {
		return "", fmt.Errorf("密文长度非法: %d", len(buf))
	}
	sum := sha256.Sum256([]byte(key))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return "", err
	}
	iv, data := buf[:aes.BlockSize], buf[aes.BlockSize:]
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(data, data)
	// 去 PKCS7 填充，校验填充合法（防越界/伪造）。
	n := int(data[len(data)-1])
	if n <= 0 || n > aes.BlockSize || n > len(data) {
		return "", fmt.Errorf("PKCS7 填充非法")
	}
	return string(data[:len(data)-n]), nil
}

// verifyCardSignature 校验卡片回调签名：hex(sha256(timestamp+nonce+encryptKey+rawBody))。
func verifyCardSignature(timestamp, nonce, encryptKey, rawBody, signature string) bool {
	sum := sha256.Sum256([]byte(timestamp + nonce + encryptKey + rawBody))
	expected := hex.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(expected), []byte(signature)) == 1
}

// resultMeta 把结果 kind 映射到卡片标题配色、状态文字、按钮样式与 toast 文案。
var resultMeta = map[string]struct{ template, label, btnType, toast string }{
	"approved": {"green", "✅ 已同意", "primary", "已同意"},
	"rejected": {"red", "❌ 已拒绝", "danger", "已拒绝"},
	"expired":  {"grey", "⏱ 已超时，未执行", "default", "已超时，未执行"},
}

// buildDecidedCard 构造审批后原地替换的卡片：保留原卡内容（工具/命中规则/发起人/参数），
// 底部「同意/拒绝」按钮换成不可点的纯状态文字（已同意/已拒绝/已超时，未执行），无按钮。
// 操作详情来自回调回传的按钮 value（v），故点击后内容不变；v 为空（如超时未命中）时只渲染标题 + 状态。
// kind 未知按 expired 处理（fail-safe）。
func buildDecidedCard(kind string, v callbackValue) map[string]interface{} {
	m, ok := resultMeta[kind]
	if !ok {
		m = resultMeta["expired"]
	}
	var els []interface{}
	if v.Tool != "" || v.Requester != "" || v.Params != "" || v.Summary != "" || v.Reason != "" || v.Purpose != "" {
		els = append(els, confirmBodyElements(v.Tool, v.Rule, v.Requester, v.Params, v.Summary, v.Reason, v.Purpose)...)
	}
	// 状态用一个「禁用、占满整行」的按钮呈现（比纯文字更显眼）；disabled 不可点，且不带 value，
	// 即便某些客户端忽略 disabled 被点到，也无 token、不触发任何决策。
	statusBtn := map[string]interface{}{
		"tag":      "button",
		"text":     map[string]interface{}{"tag": "plain_text", "content": m.label},
		"type":     m.btnType,
		"disabled": true,
		"width":    "fill", // 占满卡片宽度
	}
	els = append(els, map[string]interface{}{
		"tag": "action", "layout": "fill", "actions": []interface{}{statusBtn},
	})
	return map[string]interface{}{
		"config":   map[string]interface{}{"update_multi": true},
		"header":   cardHeader(m.template, cardTitle(Operation{Tool: v.Tool, Rule: v.Rule, Title: v.Title})),
		"elements": els,
	}
}

// cardCallbackResponse 把结果卡包成飞书「卡片回传交互」的响应体
// {"toast":{...},"card":{"type":"raw","data":<卡片>}}，飞书据此把被点击的卡片原地替换。
// toast 文案随 kind 变化（超时弹「已超时，未执行」而非「已处理」，避免误导点击人）。
// 响应结构按飞书卡片回传交互规范；若后续飞书规范有出入，以官方文档为准。
func cardCallbackResponse(kind string, card map[string]interface{}) ([]byte, error) {
	m, ok := resultMeta[kind]
	if !ok {
		m = resultMeta["expired"]
	}
	return json.Marshal(map[string]interface{}{
		"toast": map[string]interface{}{"type": "info", "content": m.toast},
		"card":  map[string]interface{}{"type": "raw", "data": card},
	})
}
