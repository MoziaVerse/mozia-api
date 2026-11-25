package service

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildClaudeUsageFromOpenAIUsageForTest(t *testing.T, oai *dto.Usage) *dto.ClaudeUsage {
	t.Helper()
	resp := ResponseOpenAI2Claude(&dto.OpenAITextResponse{Usage: *oai}, nil)
	require.NotNil(t, resp)
	require.NotNil(t, resp.Usage)
	return resp.Usage
}

func TestBuildClaudeUsageFromOpenAIUsage_SubtractsCachedTokensFromInput(t *testing.T) {
	// OpenAI 口径：prompt_tokens 是总量，cached_tokens 是其中命中缓存的部分。
	oai := &dto.Usage{PromptTokens: 13367, CompletionTokens: 8}
	oai.PromptTokensDetails.CachedTokens = 12288

	got := buildClaudeUsageFromOpenAIUsageForTest(t, oai)

	assert.Equal(t, 13367-12288, got.InputTokens, "prompt minus cached")
	assert.Equal(t, 12288, got.CacheReadInputTokens)
	assert.Equal(t, 13367, got.InputTokens+got.CacheReadInputTokens, "input + cache_read must equal OpenAI prompt total")
}

func TestBuildClaudeUsageFromOpenAIUsage_NoCacheLeavesInputUntouched(t *testing.T) {
	oai := &dto.Usage{PromptTokens: 45294, CompletionTokens: 1098}

	got := buildClaudeUsageFromOpenAIUsageForTest(t, oai)

	assert.Equal(t, 45294, got.InputTokens)
	assert.Equal(t, 0, got.CacheReadInputTokens)
}

func TestBuildClaudeUsageFromOpenAIUsage_AnthropicSemanticIsNotSubtractedTwice(t *testing.T) {
	// 已是 Anthropic 口径的用量（input 本就不含缓存）不能再扣一次。
	oai := &dto.Usage{PromptTokens: 1079, CompletionTokens: 8, UsageSemantic: "anthropic"}
	oai.PromptTokensDetails.CachedTokens = 12288

	got := buildClaudeUsageFromOpenAIUsageForTest(t, oai)

	assert.Equal(t, 1079, got.InputTokens)
}

func TestBuildClaudeUsageFromOpenAIUsage_ClampsAtZero(t *testing.T) {
	// 上游偶尔会报 cached_tokens > prompt_tokens，不能出现负数。
	oai := &dto.Usage{PromptTokens: 100}
	oai.PromptTokensDetails.CachedTokens = 120

	got := buildClaudeUsageFromOpenAIUsageForTest(t, oai)
	assert.Equal(t, 0, got.InputTokens)
}
