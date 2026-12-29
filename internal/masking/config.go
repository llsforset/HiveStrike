// Package masking applies reversible sensitive-word, secret, and personal-data
// masking to BlackLance model calls (adapted from ARTEX / magpie redact).
//
// A request body is masked before it is sent to the LLM vendor. The reply,
// including streamed tool-call arguments, is restored before the operator reads
// it, so local files and commands still receive the real value while the vendor
// only sees deterministic placeholders.
package masking

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/llsforset/blacklance/internal/redact"
)

// Config is the Data Masking setup: master switch, secrets, personal data,
// fine-grained personal categories, per-kind actions (mask/warn/block), custom
// sensitive words, custom regex rules, and allowlist entries.
type Config struct {
	Enabled      bool              `json:"enabled"`
	Secrets      bool              `json:"secrets"`
	Personal     bool              `json:"personal"`
	Kinds        map[string]bool   `json:"kinds,omitempty"`
	Actions      map[string]string `json:"actions,omitempty"`
	Words        []string          `json:"words,omitempty"`
	WordsAnyCase bool              `json:"words_any_case"`
	WordsWhole   bool              `json:"words_whole"`
	Rules        []redact.Rule     `json:"rules,omitempty"`
	Allow        []string          `json:"allow,omitempty"`
}

// DefaultConfig starts with masking disabled so CTF/default runs incur zero
// overhead, while secret and personal detectors are pre-armed once enabled.
func DefaultConfig() Config {
	return Config{Secrets: true, Personal: true, WordsWhole: true}
}

// ParseConfig reads a stored JSON document. Missing fields keep DefaultConfig.
func ParseConfig(raw string) (Config, error) {
	cfg := DefaultConfig()
	if strings.TrimSpace(raw) == "" {
		return cfg.normalized(), nil
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return Config{}, err
	}
	return cfg.normalized(), nil
}

func (c Config) normalized() Config {
	if c.Kinds == nil {
		c.Kinds = map[string]bool{}
	}
	for _, cat := range redact.Categories {
		if _, ok := c.Kinds[cat.ID]; !ok {
			c.Kinds[cat.ID] = cat.On
		}
	}
	c.Words = cleanList(c.Words, 100, 80)
	c.Allow = cleanList(c.Allow, 100, 200)
	if c.Actions == nil {
		c.Actions = map[string]string{}
	}
	return c
}

func cleanList(in []string, maxN, maxLen int) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		r := []rune(s)
		if len(r) > maxLen {
			s = string(r[:maxLen])
		}
		seen[s] = true
		out = append(out, s)
		if len(out) >= maxN {
			break
		}
	}
	return out
}

// Validate checks custom rules and per-kind actions and returns the tidied config.
func (c Config) Validate() (Config, error) {
	rules, err := redact.CheckRules(c.Rules)
	if err != nil {
		return c, err
	}
	c.Rules = rules
	for kind, action := range c.Actions {
		switch action {
		case "", "mask", redact.Warn, redact.Block:
		default:
			return c, fmt.Errorf("action for %s must be mask, warn, or block", kind)
		}
		if !redact.KindName(kind) {
			return c, fmt.Errorf("invalid kind %q", kind)
		}
	}
	return c, nil
}

// Options builds the redact.Options for one request.
func (c Config) Options(seen func(redact.Hit)) redact.Options {
	rules, err := redact.CheckRules(c.Rules)
	if err != nil {
		rules = nil
	}
	acts := map[string]string{}
	for kind, action := range c.Actions {
		if action == redact.Warn || action == redact.Block {
			acts[kind] = action
		}
	}
	return redact.Options{
		Secrets:      c.Secrets,
		Personal:     c.Personal,
		Words:        c.Words,
		WordsAnyCase: c.WordsAnyCase,
		WordsWhole:   c.WordsWhole,
		Rules:        rules,
		Kinds:        c.Kinds,
		Actions:      acts,
		Allow:        c.Allow,
		Seen:         seen,
	}
}

// KindInfo describes one placeholder kind for the UI catalog and hit filters.
type KindInfo struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Group string `json:"group"`
}

// CategoryInfo describes one fine-grained personal-data category switch.
type CategoryInfo struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	Detail    string   `json:"detail"`
	Kinds     []string `json:"kinds"`
	DefaultOn bool     `json:"default_on"`
}

// Catalog lists all built-in secrets, personal kinds, and toggleable categories.
type Catalog struct {
	Secrets    []KindInfo     `json:"secrets"`
	Personal   []KindInfo     `json:"personal"`
	Categories []CategoryInfo `json:"categories"`
	Kinds      []KindInfo     `json:"kinds"`
}

// TypeCatalog returns the built-in detector catalog for the console UI.
func TypeCatalog() Catalog {
	secrets := []KindInfo{
		{ID: "PRIVATE_KEY", Label: "私钥 (Private key)", Group: "secret"},
		{ID: "API_KEY", Label: "API 密钥 (API key)", Group: "secret"},
		{ID: "TOKEN", Label: "JWT / Token", Group: "secret"},
		{ID: "PASSWORD", Label: "口令 / 密码 (Password)", Group: "secret"},
		{ID: "SECRET", Label: "通用凭据 (Secret)", Group: "secret"},
	}
	personal := []KindInfo{
		{ID: "EMAIL", Label: "电子邮箱 (Email)", Group: "personal"},
		{ID: "PHONE", Label: "手机号 (Chinese mobile)", Group: "personal"},
		{ID: "ID_CARD", Label: "身份证号 (Chinese ID)", Group: "personal"},
		{ID: "BANK_CARD", Label: "银行卡号 (Bank card)", Group: "personal"},
	}
	modelKinds := []KindInfo{
		{ID: "PERSON", Label: "人名 (Person name)", Group: "personal"},
		{ID: "ADDRESS", Label: "地址 (Address)", Group: "personal"},
		{ID: "ACCOUNT", Label: "账号 (Account number)", Group: "personal"},
	}
	extra := []KindInfo{
		{ID: "TERM", Label: "自定义敏感词", Group: "word"},
		{ID: "CUSTOM", Label: "自定义正则规则", Group: "custom"},
	}
	cats := make([]CategoryInfo, 0, len(redact.Categories))
	var fromCats []KindInfo
	for _, cat := range redact.Categories {
		info := CategoryInfo{
			ID: cat.ID, Label: categoryLabel[cat.ID], Detail: categoryDetail[cat.ID],
			Kinds: append([]string(nil), cat.Kinds...), DefaultOn: cat.On,
		}
		if info.Label == "" {
			info.Label = cat.ID
		}
		cats = append(cats, info)
		group := cat.ID
		for _, kind := range cat.Kinds {
			fromCats = append(fromCats, KindInfo{ID: kind, Label: kindLabel(kind), Group: group})
		}
	}
	kinds := append([]KindInfo{}, secrets...)
	kinds = append(kinds, personal...)
	kinds = append(kinds, fromCats...)
	kinds = append(kinds, modelKinds...)
	kinds = append(kinds, extra...)
	return Catalog{Secrets: secrets, Personal: personal, Categories: cats, Kinds: dedupeKinds(kinds)}
}

func dedupeKinds(in []KindInfo) []KindInfo {
	seen := map[string]bool{}
	out := make([]KindInfo, 0, len(in))
	for _, k := range in {
		if seen[k.ID] {
			continue
		}
		seen[k.ID] = true
		out = append(out, k)
	}
	return out
}

func kindLabel(id string) string {
	if l, ok := kindLabels[id]; ok {
		return l
	}
	return id
}

var kindLabels = map[string]string{
	"PRIVATE_KEY": "私钥 (Private key)",
	"API_KEY":     "API 密钥 (API key)",
	"TOKEN":       "JWT / Token",
	"PASSWORD":    "口令 / 密码",
	"SECRET":      "通用凭据",
	"EMAIL":       "电子邮箱",
	"PHONE":       "手机号",
	"ID_CARD":     "身份证号",
	"BANK_CARD":   "银行卡号",
	"SSN":         "美国 SSN",
	"PASSPORT":    "护照号",
	"IBAN":        "IBAN 账号",
	"BIRTHDAY":    "出生日期",
	"MAC":         "MAC 地址",
	"SERIAL":      "设备序列号",
	"USERNAME":    "路径用户名",
	"HOSTNAME":    "主机名",
	"IP":          "公网 IP",
	"BUCKET":      "云存储桶",
	"PERSON":      "人名",
	"ADDRESS":     "地址",
	"ACCOUNT":     "账号",
	"TERM":        "自定义敏感词",
	"CUSTOM":      "自定义正则规则",
}

var categoryLabel = map[string]string{
	"ssn":      "美国社保号 (SSN)",
	"passport": "护照号 (Passport)",
	"iban":     "国际银行账号 (IBAN)",
	"birthday": "出生日期 (Birthday)",
	"mac":      "MAC 地址",
	"serial":   "设备序列号 (S/N)",
	"home":     "主目录用户名 (/Users/...)",
	"userhost": "用户名与主机名 (user@host)",
	"ip":       "公网 IP 地址",
	"bucket":   "云存储桶名称 (S3/OSS)",
}

var categoryDetail = map[string]string{
	"ssn":      "默认开启：匹配 123-45-6789 或带 SSN 前缀的 9 位数字。",
	"passport": "默认开启：匹配 passport / 护照 后的证件号。",
	"iban":     "默认开启：按 IBAN 校验和验证。",
	"birthday": "默认开启：匹配 birthday / DOB / 生日 后的日期。",
	"mac":      "默认开启：匹配 aa:bb:cc:dd:ee:ff 格式。",
	"serial":   "默认开启：匹配 S/N 或 序列号 后的值。",
	"home":     "默认关闭：将请求路径中的本机用户名替换为稳定占位符，回复时自动还原。",
	"userhost": "默认关闭：分别脱敏 user@host 中的用户名与主机名，回复时自动还原。",
	"ip":       "默认关闭：将公网 IP 替换为文档网段地址，命令回复时自动还原。",
	"bucket":   "默认关闭：脱敏云存储桶名称。",
}

// CategoryOf maps a placeholder kind to the category that owns it.
func CategoryOf(kind string) string {
	switch kind {
	case "PRIVATE_KEY", "API_KEY", "TOKEN", "PASSWORD", "SECRET":
		return "secret"
	case "EMAIL", "ID_CARD", "PHONE", "BANK_CARD", "PERSON", "ADDRESS", "ACCOUNT":
		return "personal"
	case "SSN":
		return "ssn"
	case "PASSPORT":
		return "passport"
	case "IBAN":
		return "iban"
	case "BIRTHDAY":
		return "birthday"
	case "MAC":
		return "mac"
	case "SERIAL":
		return "serial"
	case "USERNAME":
		return "home"
	case "HOSTNAME":
		return "userhost"
	case "IP":
		return "ip"
	case "BUCKET":
		return "bucket"
	case "TERM":
		return "word"
	default:
		return "custom"
	}
}

var current atomic.Pointer[Config]

func get() Config {
	if p := current.Load(); p != nil {
		return *p
	}
	return DefaultConfig().normalized()
}

// CurrentConfig returns the currently active masking configuration.
func CurrentConfig() Config { return get() }

// SetConfig installs the setup used by the next model call.
func SetConfig(cfg Config) {
	cfg = cfg.normalized()
	current.Store(&cfg)
	if cfg.Enabled {
		restoreArmed.Store(true)
	}
}

// Enabled reports whether request masking is currently active.
func Enabled() bool { return get().Enabled }
