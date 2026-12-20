// Package confirmclient verifies MCP delegations and requests approval on the calling session.
package confirmclient

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const MetaKey = "infra.example.com/confirm"

// Each bearer token can represent exactly one A2A service, independently of the human actor.
type Config struct {
	Issuer    string  `toml:"issuer" json:"issuer"`
	AgentID   string  `toml:"agent_id" json:"agent_id"`
	URL       string  `toml:"url" json:"url,omitempty"` // Deprecated: accepted for existing configurations only.
	SecretEnv string  `toml:"secret_env" json:"secret_env"`
	Service   string  `toml:"service" json:"service"`
	Scopes    []Scope `toml:"scopes" json:"scopes"`
}

type Scope struct {
	SkillID  string            `toml:"skill_id" json:"skill_id"`
	Tool     string            `toml:"tool" json:"tool"`
	Resource string            `toml:"resource" json:"resource"`
	Effect   string            `toml:"effect" json:"effect"`
	Bindings map[string]string `toml:"bindings" json:"bindings"`
}

type Client struct {
	Config
	secret   string
	consumed sync.Map
}

var errInvalid = errors.New("missing or invalid MCP delegation")

// FromEnv enables dedicated infra mode. A malformed setting must never enable legacy delivery.
func FromEnv(bearer string) (*Client, error) {
	raw, ok := os.LookupEnv("MCP_CONFIRM_CONFIG")
	if !ok {
		return nil, nil
	}
	var cfg Config
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if !json.Valid([]byte(raw)) || dec.Decode(&cfg) != nil {
		return nil, errors.New("invalid MCP_CONFIRM_CONFIG")
	}
	return New(cfg, bearer)
}

// New binds a managed endpoint to a service bearer and a separate signing key.
func New(c Config, bearer string) (*Client, error) {
	u, err := url.Parse(c.URL)
	if c.URL != "" && (err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || (u.Scheme != "https" && u.Scheme != "http")) {
		return nil, fmt.Errorf("a2a.url 必须为固定的 http(s) origin")
	}
	d := &Client{Config: c, secret: os.Getenv(c.SecretEnv)}
	if len(bearer) < 32 || strings.TrimSpace(bearer) != bearer || bearer == d.secret {
		return nil, errors.New("A2A bearer must be independent and at least 32 bytes")
	}
	if c.Issuer == "" || c.AgentID == "" || c.Service == "" || len(d.secret) < 32 || strings.TrimSpace(d.secret) != d.secret || len(c.Scopes) == 0 {
		return nil, fmt.Errorf("a2a 缺少来源、服务、权限或独立密钥（至少 32 字节）")
	}
	for _, s := range c.Scopes {
		// Explicitly opt an agent into this MCP's own token selectors and
		// approval policy. Never widen a legacy tool-specific grant.
		if s.Effect == "managed" {
			if len(c.Scopes) != 1 || s.Tool != "*" || s.SkillID != "*" || s.Resource != "*" || s.Bindings == nil || len(s.Bindings) != 0 {
				return nil, errors.New("managed scope requires one agent-wide scope with explicit empty bindings")
			}
			continue
		}
		if s.Tool == "*" || s.SkillID == "*" || s.Resource == "*" {
			return nil, errors.New("wildcards require managed scope")
		}
		if s.Tool == "" || s.SkillID == "" || s.Resource == "" || (s.Effect != "read" && s.Effect != "write") {
			return nil, fmt.Errorf("a2a.scopes 必须逐条指定工具、技能、资源和读写范围")
		}
		for k, v := range s.Bindings {
			if k == "" || v == "" {
				return nil, fmt.Errorf("a2a.scopes.bindings 不允许空键值")
			}
		}
	}
	return d, nil
}

type Claims struct {
	Iss, Aud, AgentID, EntryAgentID, RootTaskID, OperationID, IdentityID, TenantKey, SenderTenantKey, OpenID, UserID string
	Tool, Service, Resource, SkillID, Effect, TaskID, ArgsDigest, Purpose                                            string
	Exp                                                                                                              int64
}

// Delegation is request-scoped. Keep the envelope out of the plugin metadata, tool handler and audit logs.
type Delegation struct {
	claims   Claims
	consumed *sync.Map
	args     []byte
	bindings map[string]string
}

func (d *Client) signature(data string) string {
	mac := hmac.New(sha256.New, []byte(d.secret))
	mac.Write([]byte(data))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Verify authenticates the original tools/call. Ordinary endpoints reject delegated calls.
func (d *Client) Verify(tool string, args []byte, meta map[string]any) (*Delegation, error) {
	if d == nil {
		if _, ok := meta[MetaKey]; ok {
			return nil, errInvalid
		}
		return nil, nil
	}
	result := d.verify(tool, args, meta)
	if result == nil {
		return nil, errInvalid
	}
	return result, nil
}

func (d *Client) verify(tool string, args []byte, meta map[string]any) *Delegation {
	v, _ := meta[MetaKey].(map[string]any)
	token, _ := v["context"].(string)
	if len(token) > 32768 {
		return nil
	}
	payload, sig, ok := strings.Cut(token, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(d.signature(payload))) {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	var p Claims
	if err != nil || json.Unmarshal(raw, &p) != nil || p.Iss != d.Issuer || p.AgentID != d.AgentID || p.Aud != "confirm" || p.Service != d.Service || p.Tool != tool || p.Exp <= time.Now().Unix() {
		return nil
	}
	if p.EntryAgentID == "" || p.RootTaskID == "" || p.OperationID == "" || p.TaskID == "" || p.TenantKey == "" || p.OpenID == "" || p.IdentityID == "" || strings.TrimSpace(p.IdentityID) != p.IdentityID ||
		(p.UserID != "" && p.IdentityID != p.UserID) || (p.UserID == "" && p.IdentityID != p.OpenID) {
		return nil
	}
	if id, ok := meta["identity_id"]; ok && id != p.IdentityID {
		return nil
	}
	if purpose, ok := meta["purpose"]; (ok && purpose != p.Purpose) || (!ok && p.Purpose != "") {
		return nil
	}
	// Re-encode exactly the object that was validated, including if the wire JSON repeated a key.
	if len(args) == 0 {
		args = []byte("{}")
	}
	var object map[string]any
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.UseNumber()
	if !json.Valid(args) || dec.Decode(&object) != nil || object == nil {
		return nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(object) != nil {
		return nil
	}
	normalized := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	if argsDigest(normalized) != p.ArgsDigest {
		return nil
	}
	for _, s := range d.Scopes {
		if s.Effect != p.Effect || p.SkillID == "" || p.Resource == "" || p.Tool == "" {
			continue
		}
		if s.Effect != "managed" && (s.Tool != p.Tool || s.SkillID != p.SkillID || s.Resource != p.Resource) {
			continue
		}
		matched := true
		for k, v := range s.Bindings {
			if object[k] != v {
				matched = false
				break
			}
			for key := range object {
				if key != k && strings.EqualFold(k, key) {
					matched = false
					break
				}
			}
		}
		if !matched {
			continue
		}
		return &Delegation{claims: p, consumed: &d.consumed, args: normalized, bindings: s.Bindings}
	}
	return nil
}

func (d *Delegation) IdentityID() string { return d.claims.IdentityID }
func (d *Delegation) TenantKey() string  { return d.claims.TenantKey }

// LocalUserID is suitable for a tenant's cloud login cache and user allowlist.
// A guest with the same user_id in another tenant must never inherit a grant.
func (d *Delegation) LocalUserID() string {
	if d.claims.TenantKey == "" || d.claims.SenderTenantKey != d.claims.TenantKey {
		return ""
	}
	return d.claims.UserID
}

func (d *Delegation) OpenID() string            { return d.claims.OpenID }
func (d *Delegation) UserID() string            { return d.claims.UserID }
func (d *Delegation) Tool() string              { return d.claims.Tool }
func (d *Delegation) Binding(key string) string { return d.bindings[key] }
func (d *Delegation) Arguments() []byte         { return append([]byte(nil), d.args...) }
func (d *Delegation) Matches(tool, identity, effect string, args []byte) bool {
	return d.claims.IdentityID == identity && d.claims.Tool == tool && (d.claims.Effect == effect || (d.IsManaged() && (effect == "read" || effect == "write" || effect == "exec"))) && bytes.Equal(d.args, args) && time.Now().Before(d.Deadline())
}
func argsDigest(args []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(args)) }

func (d *Delegation) Resource() string    { return d.claims.Resource }
func (d *Delegation) OperationID() string { return d.claims.OperationID }
func (d *Delegation) Digest() string      { return d.claims.ArgsDigest }
func (d *Delegation) Deadline() time.Time { return time.Unix(d.claims.Exp, 0) }
func (d *Delegation) IsManaged() bool     { return d.claims.Effect == "managed" }
func (d *Delegation) IsWrite() bool       { return d.claims.Effect == "write" }
