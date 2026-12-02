package confirm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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
	redactedMask           = "***"
)

// Operation 描述待确认的一次工具调用。
type Operation struct {
	Tool, MatchedSelector, Requester, Replica string
	Labels                                    map[string]string
	Params                                    json.RawMessage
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
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("feishu %s: http %d: %s", path, resp.StatusCode, truncateBytes(string(body), 200))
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
		Code   int    `json:"code"`
		Msg    string `json:"msg"`
		Token  string `json:"tenant_access_token"`
		Expire int    `json:"expire"`
	}
	err := c.doJSON(ctx, "/open-apis/auth/v3/tenant_access_token/internal", "",
		map[string]string{"app_id": c.appID, "app_secret": c.appSecret}, &res)
	if err != nil {
		return "", err
	}
	if res.Code != 0 || res.Token == "" {
		return "", fmt.Errorf("feishu tenant_access_token: code %d: %s", res.Code, res.Msg)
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

func buildConfirmCard(token string, op Operation) map[string]interface{} {
	button := func(text, typ, choice string) map[string]interface{} {
		return map[string]interface{}{
			"tag":   "button",
			"text":  map[string]interface{}{"tag": "plain_text", "content": text},
			"type":  typ,
			"value": map[string]interface{}{"token": token, "action": choice},
		}
	}
	md := fmt.Sprintf("**工具**: %s\n**命中规则**: %s\n**发起人**: %s",
		op.Tool, op.MatchedSelector, op.Requester)
	return map[string]interface{}{
		"config": map[string]interface{}{"update_multi": true},
		"header": map[string]interface{}{
			"title":    map[string]interface{}{"tag": "plain_text", "content": "高危操作确认"},
			"template": "red",
		},
		"elements": []interface{}{
			map[string]interface{}{"tag": "div", "text": map[string]interface{}{"tag": "lark_md", "content": md}},
			// 参数摘要由模型控制，必须用 plain_text，避免注入 lark_md/@ 标记误导审批人。
			map[string]interface{}{"tag": "div", "text": map[string]interface{}{"tag": "plain_text", "content": "参数: " + paramsSummary(op.Params)}},
			map[string]interface{}{"tag": "action", "actions": []interface{}{
				button("同意", "primary", "approve"),
				button("拒绝", "danger", "reject"),
			}},
		},
	}
}

// SendConfirmCard 向接收者发送带同意/拒绝按钮的交互卡片，按钮 value 携带 token 与选择。
func (c *feishuClient) SendConfirmCard(ctx context.Context, receiveIDType, receiveID, token string, op Operation) error {
	tat, err := c.tenantToken(ctx)
	if err != nil {
		return err
	}
	content, err := json.Marshal(buildConfirmCard(token, op))
	if err != nil {
		return err
	}
	var res struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	path := "/open-apis/im/v1/messages?receive_id_type=" + receiveIDType
	err = c.doJSON(ctx, path, tat, map[string]string{
		"receive_id": receiveID,
		"msg_type":   "interactive",
		"content":    string(content),
	}, &res)
	if err != nil {
		return err
	}
	if res.Code != 0 {
		return fmt.Errorf("feishu send message: code %d: %s", res.Code, strings.TrimSpace(res.Msg))
	}
	return nil
}

// verifyCardSignature 校验卡片回调签名：hex(sha256(timestamp+nonce+encryptKey+rawBody))。
func verifyCardSignature(timestamp, nonce, encryptKey, rawBody, signature string) bool {
	sum := sha256.Sum256([]byte(timestamp + nonce + encryptKey + rawBody))
	expected := hex.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(expected), []byte(signature)) == 1
}
