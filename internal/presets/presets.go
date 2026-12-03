// Package presets provides built-in LLM provider templates and model
// metadata inference so users can configure providers with minimal friction.
package presets

import (
	"strings"

	"uart2llm/internal/config"
)

type RecommendedModel struct {
	ID              string               `json:"id"`
	DisplayName     string               `json:"display_name"`
	Metadata        config.ModelMetadata `json:"metadata"`
	FastRecommended bool                 `json:"fast_recommended,omitempty"`
}

type ProviderPreset struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Category    string             `json:"category"` // official | cn | aggregator | custom
	Protocol    string             `json:"protocol"` // openai | anthropic
	BaseURL     string             `json:"base_url"`
	Website     string             `json:"website,omitempty"`
	Description string             `json:"description"`
	Models      []RecommendedModel `json:"models"`
}

func boolPtr(v bool) *bool { return &v }

func List() []ProviderPreset {
	return []ProviderPreset{
		{
			ID:          "deepseek-openai",
			Name:        "DeepSeek (OpenAI)",
			Category:    "cn",
			Protocol:    "openai",
			BaseURL:     "https://api.deepseek.com/v1",
			Website:     "https://platform.deepseek.com",
			Description: "DeepSeek 官方 OpenAI 兼容接口（支持 Chat 与桥接 Claude Code / Codex / OpenCode）",
			Models: []RecommendedModel{
				{ID: "deepseek-chat", DisplayName: "DeepSeek V3 (Chat)", FastRecommended: true, Metadata: config.ModelMetadata{DisplayName: "DeepSeek V3", APIs: []string{"chat"}, ContextWindow: 128000, MaxOutputTokens: 8192, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "deepseek-reasoner", DisplayName: "DeepSeek R1 (Reasoner)", Metadata: config.ModelMetadata{DisplayName: "DeepSeek R1", APIs: []string{"chat"}, ContextWindow: 128000, MaxOutputTokens: 32768, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), ReasoningEfforts: []string{"medium", "high"}, Source: "inferred"}},
			},
		},
		{
			ID:          "deepseek-anthropic",
			Name:        "DeepSeek (Anthropic 原生)",
			Category:    "cn",
			Protocol:    "anthropic",
			BaseURL:     "https://api.deepseek.com/anthropic",
			Website:     "https://platform.deepseek.com",
			Description: "DeepSeek 官方 Anthropic 兼容接口，直接原生对接 Claude Code 与 Harness 搜索",
			Models: []RecommendedModel{
				{ID: "deepseek-chat", DisplayName: "DeepSeek V3 (Anthropic)", FastRecommended: true, Metadata: config.ModelMetadata{DisplayName: "DeepSeek V3", APIs: []string{"anthropic"}, ContextWindow: 128000, MaxOutputTokens: 8192, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "deepseek-reasoner", DisplayName: "DeepSeek R1 (Anthropic)", Metadata: config.ModelMetadata{DisplayName: "DeepSeek R1", APIs: []string{"anthropic"}, ContextWindow: 128000, MaxOutputTokens: 32768, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
			},
		},
		{
			ID:          "anthropic-official",
			Name:        "Anthropic Official",
			Category:    "official",
			Protocol:    "anthropic",
			BaseURL:     "https://api.anthropic.com",
			Website:     "https://console.anthropic.com",
			Description: "Anthropic 官方 Claude Messages API",
			Models: []RecommendedModel{
				{ID: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5", Metadata: config.ModelMetadata{DisplayName: "Claude Sonnet 4.5", APIs: []string{"anthropic"}, ContextWindow: 200000, MaxOutputTokens: 64000, InputModalities: []string{"text", "image"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "claude-opus-4-1", DisplayName: "Claude Opus 4.1", Metadata: config.ModelMetadata{DisplayName: "Claude Opus 4.1", APIs: []string{"anthropic"}, ContextWindow: 200000, MaxOutputTokens: 32000, InputModalities: []string{"text", "image"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "claude-3-5-haiku-20241022", DisplayName: "Claude 3.5 Haiku", FastRecommended: true, Metadata: config.ModelMetadata{DisplayName: "Claude 3.5 Haiku", APIs: []string{"anthropic"}, ContextWindow: 200000, MaxOutputTokens: 8192, InputModalities: []string{"text", "image"}, SupportsTools: boolPtr(true), Source: "inferred"}},
			},
		},
		{
			ID:          "openai-official",
			Name:        "OpenAI Official",
			Category:    "official",
			Protocol:    "openai",
			BaseURL:     "https://api.openai.com/v1",
			Website:     "https://platform.openai.com",
			Description: "OpenAI 官方接口，同时支持 Chat Completions 与 Codex Responses API",
			Models: []RecommendedModel{
				{ID: "gpt-5", DisplayName: "GPT-5", Metadata: config.ModelMetadata{DisplayName: "GPT-5", APIs: []string{"chat", "responses"}, ContextWindow: 400000, MaxOutputTokens: 128000, InputModalities: []string{"text", "image"}, ReasoningEfforts: []string{"low", "medium", "high"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "gpt-5-mini", DisplayName: "GPT-5 Mini", FastRecommended: true, Metadata: config.ModelMetadata{DisplayName: "GPT-5 Mini", APIs: []string{"chat", "responses"}, ContextWindow: 400000, MaxOutputTokens: 128000, InputModalities: []string{"text", "image"}, ReasoningEfforts: []string{"low", "medium", "high"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "gpt-4.1", DisplayName: "GPT-4.1", Metadata: config.ModelMetadata{DisplayName: "GPT-4.1", APIs: []string{"chat", "responses"}, ContextWindow: 1047576, MaxOutputTokens: 32768, InputModalities: []string{"text", "image"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "o4-mini", DisplayName: "o4-mini", Metadata: config.ModelMetadata{DisplayName: "o4-mini", APIs: []string{"chat", "responses"}, ContextWindow: 200000, MaxOutputTokens: 100000, InputModalities: []string{"text", "image"}, ReasoningEfforts: []string{"low", "medium", "high"}, SupportsTools: boolPtr(true), Source: "inferred"}},
			},
		},
		{
			ID:          "openrouter",
			Name:        "OpenRouter",
			Category:    "aggregator",
			Protocol:    "openai",
			BaseURL:     "https://openrouter.ai/api/v1",
			Website:     "https://openrouter.ai",
			Description: "聚合主流闭源/开源模型的统一 OpenAI 路由（支持桥接 Claude Code）",
			Models: []RecommendedModel{
				{ID: "anthropic/claude-sonnet-4", DisplayName: "Claude Sonnet 4 (OpenRouter)", Metadata: config.ModelMetadata{DisplayName: "Claude Sonnet 4", APIs: []string{"chat"}, ContextWindow: 200000, MaxOutputTokens: 64000, InputModalities: []string{"text", "image"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "openai/gpt-5", DisplayName: "GPT-5 (OpenRouter)", Metadata: config.ModelMetadata{DisplayName: "GPT-5", APIs: []string{"chat"}, ContextWindow: 400000, MaxOutputTokens: 128000, InputModalities: []string{"text", "image"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "deepseek/deepseek-chat-v3-0324", DisplayName: "DeepSeek V3 (OpenRouter)", FastRecommended: true, Metadata: config.ModelMetadata{DisplayName: "DeepSeek V3", APIs: []string{"chat"}, ContextWindow: 128000, MaxOutputTokens: 8192, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
			},
		},
		{
			ID:          "siliconflow",
			Name:        "硅基流动 (SiliconFlow)",
			Category:    "cn",
			Protocol:    "openai",
			BaseURL:     "https://api.siliconflow.cn/v1",
			Website:     "https://cloud.siliconflow.cn",
			Description: "国内高性价比开源模型推理平台",
			Models: []RecommendedModel{
				{ID: "deepseek-ai/DeepSeek-V3", DisplayName: "DeepSeek-V3", FastRecommended: true, Metadata: config.ModelMetadata{DisplayName: "DeepSeek-V3", APIs: []string{"chat"}, ContextWindow: 128000, MaxOutputTokens: 8192, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "deepseek-ai/DeepSeek-R1", DisplayName: "DeepSeek-R1", Metadata: config.ModelMetadata{DisplayName: "DeepSeek-R1", APIs: []string{"chat"}, ContextWindow: 128000, MaxOutputTokens: 16384, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "Qwen/Qwen2.5-Coder-32B-Instruct", DisplayName: "Qwen2.5 Coder 32B", FastRecommended: true, Metadata: config.ModelMetadata{DisplayName: "Qwen2.5 Coder 32B", APIs: []string{"chat"}, ContextWindow: 128000, MaxOutputTokens: 8192, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
			},
		},
		{
			ID:          "dashscope",
			Name:        "阿里云百炼 (DashScope)",
			Category:    "cn",
			Protocol:    "openai",
			BaseURL:     "https://dashscope.aliyuncs.com/compatible-mode/v1",
			Website:     "https://bailian.console.aliyun.com",
			Description: "阿里云百炼通义千问 OpenAI 兼容接口",
			Models: []RecommendedModel{
				{ID: "qwen3-coder-plus", DisplayName: "Qwen3 Coder Plus", Metadata: config.ModelMetadata{DisplayName: "Qwen3 Coder Plus", APIs: []string{"chat"}, ContextWindow: 1000000, MaxOutputTokens: 65536, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "qwen-plus", DisplayName: "Qwen Plus", FastRecommended: true, Metadata: config.ModelMetadata{DisplayName: "Qwen Plus", APIs: []string{"chat"}, ContextWindow: 131072, MaxOutputTokens: 16384, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
			},
		},
		{
			ID:          "zhipu-anthropic",
			Name:        "智谱 GLM (Anthropic 兼容)",
			Category:    "cn",
			Protocol:    "anthropic",
			BaseURL:     "https://open.bigmodel.cn/api/anthropic",
			Website:     "https://open.bigmodel.cn",
			Description: "智谱开放平台 Anthropic 协议入口",
			Models: []RecommendedModel{
				{ID: "glm-4.5", DisplayName: "GLM-4.5", Metadata: config.ModelMetadata{DisplayName: "GLM-4.5", APIs: []string{"anthropic"}, ContextWindow: 128000, MaxOutputTokens: 16384, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "glm-4.5-air", DisplayName: "GLM-4.5 Air", FastRecommended: true, Metadata: config.ModelMetadata{DisplayName: "GLM-4.5 Air", APIs: []string{"anthropic"}, ContextWindow: 128000, MaxOutputTokens: 16384, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
			},
		},
		{
			ID:          "zhipu-openai",
			Name:        "智谱 GLM (OpenAI)",
			Category:    "cn",
			Protocol:    "openai",
			BaseURL:     "https://open.bigmodel.cn/api/paas/v4",
			Website:     "https://open.bigmodel.cn",
			Description: "智谱开放平台 OpenAI V4 接口",
			Models: []RecommendedModel{
				{ID: "glm-4.5", DisplayName: "GLM-4.5", Metadata: config.ModelMetadata{DisplayName: "GLM-4.5", APIs: []string{"chat"}, ContextWindow: 128000, MaxOutputTokens: 16384, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "glm-4.5-air", DisplayName: "GLM-4.5 Air", FastRecommended: true, Metadata: config.ModelMetadata{DisplayName: "GLM-4.5 Air", APIs: []string{"chat"}, ContextWindow: 128000, MaxOutputTokens: 16384, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
			},
		},
		{
			ID:          "moonshot",
			Name:        "Moonshot Kimi",
			Category:    "cn",
			Protocol:    "openai",
			BaseURL:     "https://api.moonshot.cn/v1",
			Website:     "https://platform.moonshot.cn",
			Description: "月之暗面 Kimi K2 / 长上下文接口",
			Models: []RecommendedModel{
				{ID: "kimi-k2-0711-preview", DisplayName: "Kimi K2", Metadata: config.ModelMetadata{DisplayName: "Kimi K2", APIs: []string{"chat"}, ContextWindow: 128000, MaxOutputTokens: 16384, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
				{ID: "moonshot-v1-128k", DisplayName: "Moonshot 128K", FastRecommended: true, Metadata: config.ModelMetadata{DisplayName: "Moonshot 128K", APIs: []string{"chat"}, ContextWindow: 128000, MaxOutputTokens: 16384, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
			},
		},
		{
			ID:          "volcengine",
			Name:        "火山方舟 (Volcengine Ark)",
			Category:    "cn",
			Protocol:    "openai",
			BaseURL:     "https://ark.cn-beijing.volces.com/api/v3",
			Website:     "https://console.volcengine.com/ark",
			Description: "字节跳动火山方舟大模型平台",
			Models: []RecommendedModel{
				{ID: "doubao-seed-1-6-250615", DisplayName: "Doubao Seed 1.6", Metadata: config.ModelMetadata{DisplayName: "Doubao Seed 1.6", APIs: []string{"chat"}, ContextWindow: 256000, MaxOutputTokens: 32768, InputModalities: []string{"text", "image"}, SupportsTools: boolPtr(true), Source: "inferred"}},
			},
		},
		{
			ID:          "minimax-anthropic",
			Name:        "MiniMax (Anthropic 兼容)",
			Category:    "cn",
			Protocol:    "anthropic",
			BaseURL:     "https://api.minimaxi.com/anthropic",
			Website:     "https://platform.minimaxi.com",
			Description: "MiniMax 官方 Anthropic 兼容接口",
			Models: []RecommendedModel{
				{ID: "MiniMax-M1", DisplayName: "MiniMax M1", Metadata: config.ModelMetadata{DisplayName: "MiniMax M1", APIs: []string{"anthropic"}, ContextWindow: 1000000, MaxOutputTokens: 40000, InputModalities: []string{"text"}, SupportsTools: boolPtr(true), Source: "inferred"}},
			},
		},
		{
			ID:          "custom-openai",
			Name:        "自定义 OpenAI 中转 / NewAPI",
			Category:    "custom",
			Protocol:    "openai",
			BaseURL:     "https://api.example.com/v1",
			Description: "任意 OpenAI 兼容聚合站或私有 HTTPS 网关",
			Models:      []RecommendedModel{},
		},
		{
			ID:          "custom-anthropic",
			Name:        "自定义 Anthropic 中转",
			Category:    "custom",
			Protocol:    "anthropic",
			BaseURL:     "https://api.example.com/anthropic",
			Description: "任意 Anthropic Messages 协议兼容中转站",
			Models:      []RecommendedModel{},
		},
	}
}

// InferModelMetadata derives sensible capabilities for known model families.
// The boolean indicates whether the model family was explicitly recognized.
func InferModelMetadata(protocol, sourceModel string) (config.ModelMetadata, bool) {
	if protocol == "" {
		protocol = "openai"
	}
	name := strings.ToLower(strings.TrimSpace(sourceModel))
	if idx := strings.LastIndex(name, "/"); idx >= 0 && idx+1 < len(name) {
		name = name[idx+1:]
	}
	defaultAPIs := []string{"chat"}
	if protocol == "anthropic" {
		defaultAPIs = []string{"anthropic"}
	}
	fallback := config.ModelMetadata{
		DisplayName:     sourceModel,
		APIs:            append([]string(nil), defaultAPIs...),
		ContextWindow:   128000,
		MaxOutputTokens: 16384,
		InputModalities: []string{"text"},
		SupportsTools:   boolPtr(true),
		Source:          "inferred",
	}
	switch {
	case strings.HasPrefix(name, "gpt-5") || strings.Contains(name, "codex"):
		apis := []string{"chat", "responses"}
		if protocol == "anthropic" {
			apis = []string{"anthropic"}
		}
		return config.ModelMetadata{
			DisplayName:      sourceModel,
			APIs:             apis,
			ContextWindow:    400000,
			MaxOutputTokens:  128000,
			InputModalities:  []string{"text", "image"},
			ReasoningEfforts: []string{"low", "medium", "high"},
			SupportsTools:    boolPtr(true),
			Source:           "inferred",
		}, true
	case strings.HasPrefix(name, "o1") || strings.HasPrefix(name, "o3") || strings.HasPrefix(name, "o4"):
		apis := []string{"chat", "responses"}
		if protocol == "anthropic" {
			apis = []string{"anthropic"}
		}
		return config.ModelMetadata{
			DisplayName:      sourceModel,
			APIs:             apis,
			ContextWindow:    200000,
			MaxOutputTokens:  100000,
			InputModalities:  []string{"text", "image"},
			ReasoningEfforts: []string{"low", "medium", "high"},
			SupportsTools:    boolPtr(true),
			Source:           "inferred",
		}, true
	case strings.HasPrefix(name, "gpt-4.1"):
		apis := []string{"chat", "responses"}
		if protocol == "anthropic" {
			apis = []string{"anthropic"}
		}
		return config.ModelMetadata{
			DisplayName:     sourceModel,
			APIs:            apis,
			ContextWindow:   1047576,
			MaxOutputTokens: 32768,
			InputModalities: []string{"text", "image"},
			SupportsTools:   boolPtr(true),
			Source:          "inferred",
		}, true
	case strings.HasPrefix(name, "gpt-4o") || strings.HasPrefix(name, "gpt-4"):
		apis := []string{"chat", "responses"}
		if protocol == "anthropic" {
			apis = []string{"anthropic"}
		}
		return config.ModelMetadata{
			DisplayName:     sourceModel,
			APIs:            apis,
			ContextWindow:   128000,
			MaxOutputTokens: 16384,
			InputModalities: []string{"text", "image"},
			SupportsTools:   boolPtr(true),
			Source:          "inferred",
		}, true
	case strings.HasPrefix(name, "claude-"):
		maxOut := 64000
		if strings.Contains(name, "3-5") || strings.Contains(name, "3.5") || strings.Contains(name, "haiku") {
			maxOut = 8192
		}
		return config.ModelMetadata{
			DisplayName:     sourceModel,
			APIs:            append([]string(nil), defaultAPIs...),
			ContextWindow:   200000,
			MaxOutputTokens: maxOut,
			InputModalities: []string{"text", "image"},
			SupportsTools:   boolPtr(true),
			Source:          "inferred",
		}, true
	case strings.Contains(name, "deepseek-reasoner") || strings.Contains(name, "deepseek-r1"):
		return config.ModelMetadata{
			DisplayName:      sourceModel,
			APIs:             append([]string(nil), defaultAPIs...),
			ContextWindow:    128000,
			MaxOutputTokens:  32768,
			InputModalities:  []string{"text"},
			ReasoningEfforts: []string{"medium", "high"},
			SupportsTools:    boolPtr(true),
			Source:           "inferred",
		}, true
	case strings.Contains(name, "deepseek"):
		return config.ModelMetadata{
			DisplayName:     sourceModel,
			APIs:            append([]string(nil), defaultAPIs...),
			ContextWindow:   128000,
			MaxOutputTokens: 8192,
			InputModalities: []string{"text"},
			SupportsTools:   boolPtr(true),
			Source:          "inferred",
		}, true
	case strings.HasPrefix(name, "qwen") || strings.HasPrefix(name, "qwq") || strings.HasPrefix(name, "glm") ||
		strings.HasPrefix(name, "kimi") || strings.HasPrefix(name, "moonshot") || strings.HasPrefix(name, "doubao") ||
		strings.HasPrefix(name, "minimax") || strings.HasPrefix(name, "gemini"):
		ctx := 128000
		out := 16384
		if strings.Contains(name, "qwen3-coder") || strings.Contains(name, "minimax-m1") || strings.Contains(name, "gemini-2.5") {
			ctx = 1000000
			out = 32768
		}
		return config.ModelMetadata{
			DisplayName:     sourceModel,
			APIs:            append([]string(nil), defaultAPIs...),
			ContextWindow:   ctx,
			MaxOutputTokens: out,
			InputModalities: []string{"text"},
			SupportsTools:   boolPtr(true),
			Source:          "inferred",
		}, true
	}
	return fallback, false
}
