package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTextCleanerPlainAndJSONString(t *testing.T) {
	t.Parallel()
	c := NewTextCleaner()

	require.Equal(t, "hello world", c.TextTokens("  Hello,   WORLD! "))
	require.Equal(t, "hello team", c.TextTokens(`"Hello Team"`))
	require.Contains(t, c.TextTokens("Hello Team"), "hello")
	require.NotContains(t, c.TextTokens("Hello Team"), "Hello")
}

func TestTextCleanerChineseTokensIncludeSingleAndBigram(t *testing.T) {
	t.Parallel()
	c := NewTextCleaner()

	got := c.TextTokens("你好世界")
	require.Contains(t, got, "你")
	require.Contains(t, got, "你好")
	require.Contains(t, got, "好世")
	require.Contains(t, got, "世界")
	// Query and indexing use the exact same tokenizer.
	require.Equal(t, got, c.QueryTokens("你好世界"))
}

func TestTextCleanerAttachmentOnlyIndexesAllowedFields(t *testing.T) {
	t.Parallel()
	c := NewTextCleaner()
	raw := `{"schema":"aim.attachment.v1","file_id":"secret-file-id","kind":"image",` +
		`"original":{"name":"Quarterly Report","mime":"image/png","size":12,"sha256":"deadbeef"},` +
		`"thumbnail_file_id":"thumb-secret","parse_status":"ready"}`
	got := c.Clean("attachment", []string{raw})
	require.Contains(t, got, "quarterly")
	require.Contains(t, got, "report")
	require.Contains(t, got, "image")
	require.Contains(t, got, "png")
	for _, forbidden := range []string{"secret", "deadbeef", "thumb", "schema"} {
		require.NotContains(t, got, forbidden)
	}
}

func TestTextCleanerAttachmentRejectsMalformed(t *testing.T) {
	t.Parallel()
	c := NewTextCleaner()
	require.Empty(t, c.Clean("attachment", []string{`{"schema":"wrong"}`}))
	require.Empty(t, c.Clean("attachment", []string{`not-json`}))
}

func TestTextCleanerSystemExtractsReadableFieldsOnly(t *testing.T) {
	t.Parallel()
	c := NewTextCleaner()
	raw := `{"event":"member_joined","operator_id":259225724861288448,` +
		`"target_ids":[259225724861288449],"name":"研发群","avatar":"https://secret/a.png","trace_id":"abc"}`
	got := c.Clean("system", []string{raw})
	require.Contains(t, got, "member")
	require.Contains(t, got, "joined")
	require.Contains(t, got, "成员")
	require.Contains(t, got, "加入")
	require.Contains(t, got, "研发")
	require.Contains(t, got, "发群")
	for _, forbidden := range []string{"259225724861288448", "259225724861288449", "secret", "abc", "https"} {
		require.NotContains(t, got, forbidden)
	}
}

func TestTextCleanerEmptyAndPunctuation(t *testing.T) {
	t.Parallel()
	c := NewTextCleaner()
	require.Empty(t, c.TextTokens(""))
	require.Empty(t, c.TextTokens("   ... --- ... "))
	require.Empty(t, c.Clean("relation", []string{"anything"}))
	require.Empty(t, c.Clean("text", nil))
}

func TestTextCleanerTags(t *testing.T) {
	t.Parallel()
	c := NewTextCleaner()
	got := c.Clean("tags", []string{"Work Friends 同事"})
	require.Contains(t, got, "work")
	require.Contains(t, got, "friends")
	require.Contains(t, got, "同事")
}

func TestCleanerNeverReturnsHTMLOrSnippet(t *testing.T) {
	t.Parallel()
	c := NewTextCleaner()
	got := c.Clean("text", []string{"<mark>hello</mark>"})
	require.False(t, strings.Contains(got, "<"))
	require.Equal(t, "mark hello", got)
}
