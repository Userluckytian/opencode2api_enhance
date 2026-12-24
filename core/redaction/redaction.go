// Package redaction wires magpie's MIT-licensed redact rules engine into
// opencode2api. It masks secrets, personal data, user words and custom rules
// before a provider request leaves the process, and restores the values in
// the response (JSON and SSE).
//
// The first integration phase is rules-only: no local model and no image
// OCR. The built-in rules and their validators come from magpie's
// internal/redact package (copied under core/redact with its MIT license).
package redaction

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/6Kmfi6HP/opencode2api/core/redact"
)

// Category is one personal-data switch, mirroring redact.Categories.
type Category struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
	On      bool   `json:"on"`
}

// categories are the fine-grained personal data switches, in display order.
// IDs and defaults match magpie's redact.Categories.
var categories = []Category{
	{ID: "ssn", Name: "社会安全号（SSN）", Summary: "如 123-45-6789 或 SSN 后的 9 位数字", On: true},
	{ID: "passport", Name: "护照号码", Summary: "护照 / Passport / 护照号后的号码", On: true},
	{ID: "iban", Name: "IBAN", Summary: "带 mod 97 校验的银行账号", On: true},
	{ID: "birthday", Name: "生日", Summary: "生日 / DOB / 出生日期后的日期", On: true},
	{ID: "mac", Name: "MAC 地址", Summary: "aa:bb:cc:dd:ee:ff 或连字符形式", On: true},
	{ID: "serial", Name: "序列号", Summary: "Serial / S/N / 序列号后的编号", On: true},
	{ID: "uscc", Name: "统一社会信用代码", Summary: "18 位统一社会信用代码（带校验）", On: false},
	{ID: "home", Name: "家目录用户名", Summary: "/Users/xxx、/home/xxx 中的用户名", On: false},
	{ID: "userhost", Name: "user@host", Summary: "主机名与登录用户组合", On: false},
	{ID: "ip", Name: "公网 IP 地址", Summary: "IPv4 公网地址（排除版本号等）", On: false},
	{ID: "bucket", Name: "云存储 Bucket", Summary: "对象存储的 bucket / container 名", On: false},
}

// Config is the persisted redaction configuration (config.json -> "redaction").
type Config struct {
	Enabled bool `json:"enabled"`
	// Secrets covers API keys, private keys, tokens, passwords, connection
	// strings and the user's custom rules.
	Secrets bool `json:"secrets"`
	// Personal is the master switch for emails, phone numbers, ID / bank card
	// numbers and the fine-grained Kinds below.
	Personal     bool            `json:"personal"`
	Kinds        map[string]bool `json:"kinds,omitempty"`
	Words        []string        `json:"words,omitempty"`
	WordsAnyCase bool            `json:"words_any_case,omitempty"`
	WordsWhole   bool            `json:"words_whole,omitempty"`
	Rules        []redact.Rule   `json:"rules,omitempty"`
	// Actions holds per-kind overrides: kind -> ""|"mask"|"warn"|"block".
	// The group actions below cover the common case; Actions wins over them.
	Actions map[string]string `json:"actions,omitempty"`
	// Group actions: "" or "mask" (default), "warn" (send as written and
	// record) or "block" (hold the request back, never send).
	ActionSecrets  string   `json:"action_secrets,omitempty"`
	ActionPersonal string   `json:"action_personal,omitempty"`
	ActionWords    string   `json:"action_words,omitempty"`
	Allow          []string `json:"allow,omitempty"`
	Shape          bool     `json:"shape,omitempty"`
}

// DefaultConfig is what a fresh installation shows in Settings. Masking stays
// off until the user turns it on, so the enabled sub-switches are harmless.
func DefaultConfig() Config {
	return Config{Enabled: false, Secrets: true, Personal: true}
}

// ActionKind is one value kind that may have its own Mask/Warn/Block action.
type ActionKind struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Group string `json:"group"` // secret | personal | word
}

// secretActionKinds are the action rows shown for secrets (mirroring magpie's
// MASK_SECRET_KINDS). Custom rule kinds are appended from the config.
var secretActionKinds = []ActionKind{
	{ID: "API_KEY", Name: "API 密钥", Group: "secret"},
	{ID: "PRIVATE_KEY", Name: "私钥", Group: "secret"},
	{ID: "TOKEN", Name: "令牌（Token）", Group: "secret"},
	{ID: "PASSWORD", Name: "密码", Group: "secret"},
	{ID: "SECRET", Name: "其他机密", Group: "secret"},
}

// personalActionKinds are the personal kinds hidden behind "show all kinds"
// in magpie's settings. They are appended after the secret rows.
var personalActionKinds = []ActionKind{
	{ID: "EMAIL", Name: "邮箱", Group: "personal"},
	{ID: "PHONE", Name: "手机号", Group: "personal"},
	{ID: "ID_CARD", Name: "身份证号", Group: "personal"},
	{ID: "BANK_CARD", Name: "银行卡号", Group: "personal"},
	{ID: "SSN", Name: "社会安全号（SSN）", Group: "personal"},
	{ID: "PASSPORT", Name: "护照号码", Group: "personal"},
	{ID: "IBAN", Name: "IBAN", Group: "personal"},
	{ID: "BIRTHDAY", Name: "生日", Group: "personal"},
	{ID: "MAC", Name: "MAC 地址", Group: "personal"},
	{ID: "SERIAL", Name: "序列号", Group: "personal"},
	{ID: "USCC", Name: "统一社会信用代码", Group: "personal"},
	{ID: "USERNAME", Name: "用户名", Group: "personal"},
	{ID: "HOSTNAME", Name: "主机名", Group: "personal"},
	{ID: "IP", Name: "IP 地址", Group: "personal"},
	{ID: "BUCKET", Name: "云存储 Bucket", Group: "personal"},
}

func actionKindsFor(cfg Config) []ActionKind {
	out := make([]ActionKind, 0, len(secretActionKinds)+len(personalActionKinds)+len(cfg.Rules)+1)
	seen := map[string]bool{}
	add := func(k ActionKind) {
		if k.ID == "" || seen[k.ID] {
			return
		}
		seen[k.ID] = true
		out = append(out, k)
	}
	for _, k := range secretActionKinds {
		add(k)
	}
	for _, r := range cfg.Rules {
		kind := redact.RuleKind(r.Kind)
		add(ActionKind{ID: kind, Name: kind, Group: "secret"})
	}
	if len(cfg.Words) > 0 {
		add(ActionKind{ID: "TERM", Name: "自定义词", Group: "word"})
	}
	for _, k := range personalActionKinds {
		add(k)
	}
	// Keep any explicit per-kind choice whose kind the lists above don't name,
	// so it stays visible and can be undone (as magpie does).
	extra := make([]string, 0, len(cfg.Actions))
	for k := range cfg.Actions {
		if k != "" && !seen[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	for _, k := range extra {
		g, name := "secret", k
		if k == "TERM" {
			g, name = "word", "自定义词"
		}
		add(ActionKind{ID: k, Name: name, Group: g})
	}
	return out
}

// View is GET /api/admin/redaction's response.
type View struct {
	Config      Config       `json:"config"`
	Categories  []Category   `json:"categories"`
	Active      bool         `json:"active"`
	Engine      string       `json:"engine"`
	Scope       string       `json:"scope"`
	ActionKinds []ActionKind `json:"action_kinds"`
}

// Hit is one masked value summary (no raw value is ever present).
type Hit struct {
	Placeholder string `json:"placeholder"`
	Kind        string `json:"kind"`
	By          string `json:"by"`
	Action      string `json:"action,omitempty"`
	Head        string `json:"head,omitempty"`
	Len         int    `json:"len,omitempty"`
	Count       int    `json:"count,omitempty"`
}

// BlockedError means a value's action is "block": the request must not leave.
// Its message carries only the kind and a hint, never the value.
type BlockedError struct {
	Kind string
	Head string
	Len  int
}

func (e *BlockedError) Error() string {
	if e.Head != "" {
		return fmt.Sprintf("redaction blocked a %s value (%s…, %d characters)", e.Kind, e.Head, e.Len)
	}
	return fmt.Sprintf("redaction blocked a %s value (%d characters)", e.Kind, e.Len)
}

// secretKinds are the built-in secret placeholder kinds; custom rules add
// their own kinds to this set when group actions are expanded.
var secretKinds = []string{
	"API_KEY", "PRIVATE_KEY", "TOKEN", "PASSWORD", "SECRET", "SEED_PHRASE",
	"WALLET_KEY", "BIP32_KEY", "WIF_KEY", "SOLANA_KEY", "SOLANA_KEYPAIR",
	"SUI_KEY", "NEAR_KEY", "APTOS_KEY", "STELLAR_KEY", "ZCASH_KEY",
	"AGE_KEY", "NOSTR_KEY",
}

var personalKinds = []string{
	"EMAIL", "PHONE", "ID_CARD", "BANK_CARD",
	"SSN", "PASSPORT", "IBAN", "BIRTHDAY", "MAC", "SERIAL", "USCC",
	"USERNAME", "HOSTNAME", "IP", "BUCKET",
}

// Normalize trims, validates and copies cfg. It returns an error for an
// invalid custom rule or action so the settings page can show it.
func Normalize(cfg Config) (Config, error) {
	out := Config{
		Enabled:        cfg.Enabled,
		Secrets:        cfg.Secrets,
		Personal:       cfg.Personal,
		WordsAnyCase:   cfg.WordsAnyCase,
		WordsWhole:     cfg.WordsWhole,
		Shape:          cfg.Shape,
		ActionSecrets:  cfg.ActionSecrets,
		ActionPersonal: cfg.ActionPersonal,
		ActionWords:    cfg.ActionWords,
	}
	if len(cfg.Kinds) > 0 {
		out.Kinds = make(map[string]bool, len(cfg.Kinds))
		known := map[string]bool{}
		for _, c := range categories {
			known[c.ID] = true
		}
		for id, on := range cfg.Kinds {
			if known[id] {
				out.Kinds[id] = on
			}
		}
		if len(out.Kinds) == 0 {
			out.Kinds = nil
		}
	}
	out.Words = cleanList(cfg.Words)
	out.Allow = cleanList(cfg.Allow)
	rules, err := redact.CheckRules(cfg.Rules)
	if err != nil {
		return Config{}, err
	}
	out.Rules = rules
	var aerr error
	if out.ActionSecrets, aerr = cleanAction(out.ActionSecrets); aerr != nil {
		return Config{}, fmt.Errorf("action_secrets: %w", aerr)
	}
	if out.ActionPersonal, aerr = cleanAction(out.ActionPersonal); aerr != nil {
		return Config{}, fmt.Errorf("action_personal: %w", aerr)
	}
	if out.ActionWords, aerr = cleanAction(out.ActionWords); aerr != nil {
		return Config{}, fmt.Errorf("action_words: %w", aerr)
	}
	if len(cfg.Actions) > 0 {
		out.Actions = make(map[string]string, len(cfg.Actions))
		for k, v := range cfg.Actions {
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			v, err := cleanAction(v)
			if err != nil {
				return Config{}, fmt.Errorf("actions[%s]: %w", k, err)
			}
			// Keep "mask" as an explicit empty override so it can cancel a
			// group action; buildOptions interprets "" as masking.
			out.Actions[k] = v
		}
		if len(out.Actions) == 0 {
			out.Actions = nil
		}
	}
	return out, nil
}

func cleanAction(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "mask":
		return "", nil
	case "warn":
		return redact.Warn, nil
	case "block":
		return redact.Block, nil
	}
	return "", fmt.Errorf("want mask, warn or block, got %q", s)
}

func cleanList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneConfig(c *Config) Config {
	if c == nil {
		return Config{}
	}
	out := *c
	if c.Kinds != nil {
		out.Kinds = make(map[string]bool, len(c.Kinds))
		for k, v := range c.Kinds {
			out.Kinds[k] = v
		}
	}
	if c.Actions != nil {
		out.Actions = make(map[string]string, len(c.Actions))
		for k, v := range c.Actions {
			out.Actions[k] = v
		}
	}
	out.Words = append([]string(nil), c.Words...)
	out.Allow = append([]string(nil), c.Allow...)
	out.Rules = append([]redact.Rule(nil), c.Rules...)
	return out
}

// current holds the configuration loaded from config.json, refreshed by the
// config watcher. A nil value is a disabled configuration.
var current atomic.Pointer[Config]

// SetConfig stores the process's effective redaction configuration.
func SetConfig(c *Config) {
	cp := cloneConfig(c)
	current.Store(&cp)
}

// CurrentConfig returns a copy of the effective configuration.
func CurrentConfig() Config {
	if p := current.Load(); p != nil {
		return cloneConfig(p)
	}
	return Config{}
}

// Active reports whether the response restore layer should wrap writers.
// It is true whenever the master switch is on, even if no value currently
// masks, so placeholders from earlier turns can still be restored.
func Active() bool {
	p := current.Load()
	return p != nil && p.Enabled
}

// MaskingWanted reports whether the config actually covers any text.
func MaskingWanted(cfg Config) bool {
	return cfg.Enabled && (cfg.Secrets || cfg.Personal || len(cfg.Words) > 0)
}

// SetKeyPath sets the persistent HMAC key file used for stable placeholders.
// It must be called before the first placeholder is generated.
func SetKeyPath(path string) { redact.SetKeyPath(path) }

// CategoriesView returns the fine-grained categories with their effective
// on/off state from cfg.
func CategoriesView(cfg Config) []Category {
	out := make([]Category, len(categories))
	copy(out, categories)
	for i := range out {
		if v, ok := cfg.Kinds[out[i].ID]; ok {
			out[i].On = v
		}
	}
	return out
}

// ViewOf builds the Settings API view for cfg.
func ViewOf(cfg Config) View {
	return View{
		Config:      cloneConfig(&cfg),
		Categories:  CategoriesView(cfg),
		Active:      cfg.Enabled,
		Engine:      "rules",
		Scope:       "统一模块：覆盖供应商服务（默认 30080，可配置为其它端口）与免费层网关（40080）；当前为规则引擎，本地模型与图片 OCR 后续提供。",
		ActionKinds: actionKindsFor(cfg),
	}
}

// buildOptions turns cfg into redact.Options, expanding the group actions.
func buildOptions(cfg Config) redact.Options {
	o := redact.Options{
		Secrets:      cfg.Secrets,
		Personal:     cfg.Personal,
		Kinds:        cfg.Kinds,
		Words:        cfg.Words,
		WordsAnyCase: cfg.WordsAnyCase,
		WordsWhole:   cfg.WordsWhole,
		Rules:        cfg.Rules,
		Allow:        cfg.Allow,
		Shape:        cfg.Shape,
	}
	acts := map[string]string{}
	add := func(kinds []string, act string) {
		if act == "" {
			return
		}
		for _, k := range kinds {
			acts[k] = act
		}
	}
	add(secretKinds, cfg.ActionSecrets)
	for _, r := range cfg.Rules {
		add([]string{r.Kind}, cfg.ActionSecrets)
	}
	add(personalKinds, cfg.ActionPersonal)
	add([]string{"TERM"}, cfg.ActionWords)
	// Explicit per-kind overrides win over the group actions.
	for k, v := range cfg.Actions {
		if v == "" {
			delete(acts, k)
		} else {
			acts[k] = v
		}
	}
	if len(acts) > 0 {
		o.Actions = acts
	}
	return o
}

// GroupHits sums raw per-occurrence hits into one row per placeholder.
func GroupHits(raw []redact.Hit) []Hit {
	idx := map[string]int{}
	var out []Hit
	for _, h := range raw {
		key := h.Placeholder + "\x00" + h.Action + "\x00" + h.Kind
		if i, ok := idx[key]; ok {
			out[i].Count++
			continue
		}
		idx[key] = len(out)
		out = append(out, Hit{
			Placeholder: h.Placeholder,
			Kind:        h.Kind,
			By:          h.By,
			Action:      h.Action,
			Head:        h.Head,
			Len:         h.Len,
			Count:       1,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Placeholder < out[j].Placeholder
	})
	return out
}

// MaskedPlaces counts places that were actually replaced (warn hits are sent
// as written and are not counted).
func MaskedPlaces(raw []redact.Hit) int {
	n := 0
	for _, h := range raw {
		if h.Action != redact.Warn {
			n++
		}
	}
	return n
}

// MaskJSON masks one OpenAI-Chat-shaped request body with the saved settings.
// It returns the masked body, the hits and an error when the request must be
// blocked or masking failed (fail closed).
func MaskJSON(body []byte) ([]byte, []redact.Hit, error) {
	cfg := CurrentConfig()
	if !MaskingWanted(cfg) {
		return body, nil, nil
	}
	return MaskJSONWithConfig(body, cfg)
}

// MaskJSONWithConfig masks body using cfg explicitly (cfg.Enabled is honored).
func MaskJSONWithConfig(body []byte, cfg Config) (out []byte, hits []redact.Hit, err error) {
	if !MaskingWanted(cfg) {
		return body, nil, nil
	}
	o := buildOptions(cfg)
	o.Seen = func(h redact.Hit) { hits = append(hits, h) }
	defer func() {
		if r := recover(); r != nil {
			out, hits, err = nil, nil, fmt.Errorf("redaction failed: %v", r)
		}
	}()
	out, _ = redact.MaskJSON(body, o)
	for i := range hits {
		if hits[i].Action == redact.Block {
			h := hits[i]
			return out, hits, &BlockedError{Kind: h.Kind, Head: h.Head, Len: h.Len}
		}
	}
	return out, hits, nil
}

// Preview masks text with cfg for the Settings "Try it" box. It remembers
// nothing: no placeholder value is kept and nothing is cached as known.
func Preview(text string, cfg Config) (masked string, hits []redact.Hit, err error) {
	o := buildOptions(cfg)
	o.Seen = func(h redact.Hit) { hits = append(hits, h) }
	defer func() {
		if r := recover(); r != nil {
			masked, hits, err = text, nil, fmt.Errorf("redaction preview failed: %v", r)
		}
	}()
	masked = redact.Preview(text, o)
	return masked, hits, nil
}

// WrapWriter wraps w so placeholders written in the response are restored.
// The caller must call finish when the handler returns.
func WrapWriter(w http.ResponseWriter) (http.ResponseWriter, func()) {
	rw := redact.NewWriter(w)
	return rw, rw.Finish
}

// Scrub returns s with secrets replaced by [REDACTED:KIND] for logs/archives.
func Scrub(s string) string { return redact.Scrub(s) }

// IsBlocked reports whether err is a BlockedError.
func IsBlocked(err error) bool {
	var b *BlockedError
	return errors.As(err, &b)
}

// SafeErrorMessage returns a user-facing explanation that names only the
// kind and a short hint, never the masked value. Shared by protocol handlers
// and the transparent proxy adapter.
func SafeErrorMessage(err error) string {
	var b *BlockedError
	if errors.As(err, &b) {
		hint := b.Kind
		if b.Head != "" {
			hint += fmt.Sprintf("（%s…，%d 字符）", b.Head, b.Len)
		}
		return "请求被隐私脱敏拦截：命中 " + hint + "，未发送到上游。"
	}
	return "隐私脱敏处理失败，请求未发送到上游。"
}
