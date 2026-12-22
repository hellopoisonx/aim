package service

import (
	"encoding/json"
	"strings"
	"unicode"

	sharedattachment "github.com/hellopoisonx/aim/app/shared/attachment"
	"golang.org/x/text/unicode/norm"
)

// TextCleaner turns raw business text into the tsvector token string used by
// both real-time consumers and backfill. It keeps everything in memory; callers
// must never log its output.
type TextCleaner struct{}

func NewTextCleaner() *TextCleaner { return &TextCleaner{} }

// Clean produces the token string for one projection content type.
func (c *TextCleaner) Clean(contentType string, textFields []string) string {
	switch contentType {
	case "attachment":
		return c.AttachmentTokens(textFields, true)
	case "system":
		return c.SystemTokens(joinFields(textFields))
	case "tags":
		return c.TextTokens(textFields...)
	case "relation":
		return ""
	default:
		return c.TextTokens(textFields...)
	}
}

// QueryTokens tokenizes a user query with the same rules as indexed text.
func (c *TextCleaner) QueryTokens(query string) string {
	return c.TextTokens(query)
}

func joinFields(fields []string) string {
	return strings.Join(fields, " ")
}

// TextTokens normalizes plain text (and JSON-quoted strings from the archive
// format) into the token string fed to to_tsvector/plainto_tsquery.
func (c *TextCleaner) TextTokens(parts ...string) string {
	var normalized []string
	for _, part := range parts {
		if part == "" {
			continue
		}
		raw := unpackJSONString(part)
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			normalized = append(normalized, trimmed)
		}
	}
	return tokenizeText(strings.Join(normalized, " "))
}

// AttachmentTokens indexes only the allowed attachment metadata: original name,
// kind and mime. Object keys, URLs, hashes and media bytes are never included.
func (c *TextCleaner) AttachmentTokens(parts []string, validate bool) string {
	for _, part := range parts {
		raw := strings.TrimSpace(unpackJSONString(part))
		if raw == "" {
			continue
		}
		var content sharedattachment.Content
		if validate {
			parsed, err := sharedattachment.ParseContent(raw)
			if err != nil {
				continue
			}
			content = *parsed
		} else if err := json.Unmarshal([]byte(raw), &content); err != nil {
			continue
		}
		fields := []string{content.Original.Name, content.Kind, content.Original.Mime}
		return tokenizeText(strings.Join(fields, " "))
	}
	return ""
}

var systemEventText = map[string]string{
	"member_joined":        "成员加入 member joined",
	"member_left":          "成员退出 member left",
	"member_removed":       "成员移出 member removed",
	"group_renamed":        "群聊改名 group renamed",
	"group_avatar_changed": "群头像更新 group avatar changed",
	"group_dismissed":      "群聊解散 group dismissed",
}

// SystemTokens extracts readable strings from a group system message payload.
// Operator/target ids, trace fields, avatars and URLs are machine data and are
// excluded.
func (c *TextCleaner) SystemTokens(raw string) string {
	raw = strings.TrimSpace(unpackJSONString(raw))
	if raw == "" || !strings.HasPrefix(raw, "{") {
		return tokenizeText(raw)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return ""
	}
	var parts []string
	if event, ok := payload["event"].(string); ok {
		parts = append(parts, event)
		if readable, ok := systemEventText[event]; ok {
			parts = append(parts, readable)
		}
	}
	for key, value := range payload {
		if key == "event" || !readableSystemKey(key) {
			continue
		}
		parts = append(parts, collectReadableStrings(value)...)
	}
	return tokenizeText(strings.Join(parts, " "))
}

func readableSystemKey(key string) bool {
	return key == "name" || strings.HasSuffix(key, "_name") || key == "target_names"
}

func collectReadableStrings(value any) []string {
	switch v := value.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return nil
		}
		return []string{trimmed}
	case []any:
		var out []string
		for _, item := range v {
			out = append(out, collectReadableStrings(item)...)
		}
		return out
	default:
		return nil
	}
}

func unpackJSONString(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 2 && strings.HasPrefix(trimmed, `"`) && strings.HasSuffix(trimmed, `"`) {
		var s string
		if err := json.Unmarshal([]byte(trimmed), &s); err == nil {
			return s
		}
	}
	return trimmed
}

func tokenizeText(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	normalized := strings.ToLower(norm.NFKC.String(raw))
	var (
		tokens []string
		latin  []rune
	)
	flushLatin := func() {
		if len(latin) == 0 {
			return
		}
		tokens = append(tokens, string(latin))
		latin = latin[:0]
	}
	runes := []rune(normalized)
	for i := 0; i < len(runes); {
		r := runes[i]
		switch {
		case unicode.Is(unicode.Han, r):
			flushLatin()
			start := i
			for i < len(runes) && unicode.Is(unicode.Han, runes[i]) {
				i++
			}
			run := runes[start:i]
			for j := range run {
				tokens = append(tokens, string(run[j]))
			}
			for j := 0; j+1 < len(run); j++ {
				tokens = append(tokens, string(run[j:j+2]))
			}
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			latin = append(latin, r)
			i++
		default:
			flushLatin()
			i++
		}
	}
	flushLatin()
	return joinUniqueTokens(tokens)
}

func joinUniqueTokens(tokens []string) string {
	if len(tokens) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, len(tokens))
	unique := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if token == "" {
			continue
		}
		if _, ok := seen[token]; ok {
			continue
		}
		seen[token] = struct{}{}
		unique = append(unique, token)
	}
	return strings.Join(unique, " ")
}
