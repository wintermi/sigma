// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/headerutil"
)

type completionsCompat struct {
	supportsStore                               bool
	supportsDeveloperRole                       bool
	reasoningFormat                             sigma.OpenAICompletionsReasoningFormat
	supportsReasoningEffort                     bool
	supportsStreamingUsage                      bool
	supportsStrictTools                         bool
	supportsRequiredToolChoice                  bool
	supportsToolStream                          bool
	supportsGrammarTools                        bool
	supportsFinishReason                        bool
	thinkingTokenBudgetField                    sigma.OpenAICompletionsThinkingTokenBudgetField
	supportsJSONSchemaResponseFormat            bool
	maxTokensField                              sigma.OpenAICompletionsMaxTokensField
	cacheControlFormat                          sigma.OpenAICompletionsCacheControlFormat
	supportsMessageCacheControl                 bool
	supportsSessionAffinity                     bool
	supportsLongCacheRetention                  bool
	requiresToolResultName                      bool
	requiresAssistantAfterToolResult            bool
	requiresToolsForToolHistory                 bool
	requiresAssistantContent                    bool
	supportsPromptCacheKey                      bool
	requiresReasoningContentOnAssistantMessages bool
	foldMidConversationDeveloperMessages        bool
	openRouterRouting                           *sigma.OpenRouterRoutingPreference
	vercelAIGatewayRouting                      *sigma.VercelAIGatewayRoutingPreference
	deferredToolsMode                           deferredToolsMode
	classifyEmptyStop                           func(sigma.Model, string) (sigma.StopReason, error)
}

type deferredToolsMode string

const deferredToolsModeKimi deferredToolsMode = "kimi"

func openAICompletionsCompat(model sigma.Model, baseURL string) completionsCompat {
	compat := detectedCompletionsCompat(model, baseURL)
	compat.supportsPromptCacheKey = true
	if model.OpenAICompletionsCompat == nil {
		if model.Provider == sigma.ProviderFireworks && model.ProviderMetadata["deferredToolsMode"] == string(deferredToolsModeKimi) {
			compat.deferredToolsMode = deferredToolsModeKimi
		}
		return compat
	}

	override := model.OpenAICompletionsCompat
	compat.supportsStore = supportOverride(compat.supportsStore, override.SupportsStore)
	compat.supportsDeveloperRole = supportOverride(compat.supportsDeveloperRole, override.SupportsDeveloperRole)
	compat.supportsReasoningEffort = supportOverride(compat.supportsReasoningEffort, override.SupportsReasoningEffort)
	compat.supportsStreamingUsage = supportOverride(compat.supportsStreamingUsage, override.SupportsStreamingUsage)
	compat.supportsStrictTools = supportOverride(compat.supportsStrictTools, override.SupportsStrictTools)
	compat.supportsRequiredToolChoice = supportOverride(compat.supportsRequiredToolChoice, override.SupportsRequiredToolChoice)
	compat.supportsToolStream = supportOverride(compat.supportsToolStream, override.SupportsToolStream)
	compat.supportsGrammarTools = supportOverride(compat.supportsGrammarTools, override.SupportsGrammarTools)
	compat.supportsFinishReason = supportOverride(compat.supportsFinishReason, override.SupportsFinishReason)
	if override.ThinkingTokenBudgetField != sigma.OpenAICompletionsThinkingTokenBudgetDefault {
		compat.thinkingTokenBudgetField = override.ThinkingTokenBudgetField
	} else {
		switch override.SupportsThinkingTokenBudget {
		case sigma.OpenAICompatSupported:
			compat.thinkingTokenBudgetField = sigma.OpenAICompletionsThinkingTokenBudget
		case sigma.OpenAICompatUnsupported:
			compat.thinkingTokenBudgetField = sigma.OpenAICompletionsThinkingTokenBudgetDefault
		case sigma.OpenAICompatDefault:
		}
	}
	compat.supportsJSONSchemaResponseFormat = supportOverride(
		compat.supportsJSONSchemaResponseFormat,
		override.SupportsJSONSchemaResponseFormat,
	)
	compat.supportsSessionAffinity = supportOverride(compat.supportsSessionAffinity, override.SupportsSessionAffinity)
	compat.supportsLongCacheRetention = supportOverride(compat.supportsLongCacheRetention, override.SupportsLongCacheRetention)
	compat.requiresToolResultName = supportOverride(compat.requiresToolResultName, override.RequiresToolResultName)
	compat.requiresAssistantAfterToolResult = supportOverride(compat.requiresAssistantAfterToolResult, override.RequiresAssistantAfterToolResult)
	compat.requiresToolsForToolHistory = supportOverride(compat.requiresToolsForToolHistory, override.RequiresToolsForToolHistory)
	compat.requiresAssistantContent = supportOverride(compat.requiresAssistantContent, override.RequiresAssistantContent)
	compat.supportsPromptCacheKey = supportOverride(compat.supportsPromptCacheKey, override.SupportsPromptCacheKey)
	if override.ReasoningFormat != sigma.OpenAICompletionsReasoningDefault {
		compat.reasoningFormat = override.ReasoningFormat
		if compat.reasoningFormat == sigma.OpenAICompletionsReasoningAntLing {
			compat.reasoningFormat = sigma.OpenAICompletionsReasoningDeepSeek
		}
	}
	if compat.reasoningFormat == sigma.OpenAICompletionsReasoningZAI {
		compat.requiresReasoningContentOnAssistantMessages = true
		// Z.ai controls thinking with thinking.type; only models that declare
		// reasoning_effort support also receive it.
		if override.SupportsReasoningEffort == "" {
			compat.supportsReasoningEffort = false
		}
	}
	compat.requiresReasoningContentOnAssistantMessages = supportOverride(
		compat.requiresReasoningContentOnAssistantMessages,
		override.RequiresReasoningContentOnAssistantMessages,
	)
	if override.MaxTokensField != sigma.OpenAICompletionsMaxTokensDefault {
		compat.maxTokensField = override.MaxTokensField
	}
	if override.CacheControlFormat != sigma.OpenAICompletionsCacheControlDefault {
		compat.cacheControlFormat = override.CacheControlFormat
		compat.supportsMessageCacheControl = true
	}
	if override.OpenRouterRouting != nil {
		compat.openRouterRouting = override.OpenRouterRouting
	}
	if override.VercelAIGatewayRouting != nil {
		compat.vercelAIGatewayRouting = override.VercelAIGatewayRouting
	}
	if model.Provider == sigma.ProviderFireworks && model.ProviderMetadata["deferredToolsMode"] == string(deferredToolsModeKimi) {
		compat.deferredToolsMode = deferredToolsModeKimi
	}
	if supported, ok := model.ProviderMetadata["supportsMidConvoSystemMessages"].(bool); ok {
		compat.foldMidConversationDeveloperMessages = !supported
	}
	return compat
}

func detectedCompletionsCompat(model sigma.Model, baseURL string) completionsCompat {
	provider := model.Provider
	compat := conservativeCompletionsCompat()
	host := baseURLHost(baseURL)
	providerText := strings.ToLower(string(provider))

	switch {
	case provider == sigma.ProviderOpenAI || host == "api.openai.com":
		return completionsCompat{
			supportsStore:                    true,
			supportsDeveloperRole:            true,
			reasoningFormat:                  sigma.OpenAICompletionsReasoningEffort,
			supportsReasoningEffort:          true,
			supportsStreamingUsage:           true,
			supportsStrictTools:              true,
			supportsRequiredToolChoice:       true,
			supportsFinishReason:             true,
			supportsJSONSchemaResponseFormat: true,
			maxTokensField:                   sigma.OpenAICompletionsMaxCompletionTokens,
			cacheControlFormat:               sigma.OpenAICompletionsCacheControlMessage,
			supportsMessageCacheControl:      false,
			supportsLongCacheRetention:       true,
		}
	case provider == sigma.ProviderOpenRouter || strings.Contains(host, "openrouter.ai"):
		compat.supportsStreamingUsage = true
		compat.supportsSessionAffinity = true
		// OpenRouter caches non-Anthropic models automatically; only Anthropic
		// routes accept explicit cache_control breakpoints.
		compat.cacheControlFormat = sigma.OpenAICompletionsCacheControlMessage
		compat.supportsMessageCacheControl = false
		compat.reasoningFormat = sigma.OpenAICompletionsReasoningObject
		if strings.HasPrefix(string(model.ID), "anthropic/") {
			compat.cacheControlFormat = sigma.OpenAICompletionsCacheControlAnthropic
		}
		compat.openRouterRouting = &sigma.OpenRouterRoutingPreference{}
		compat.classifyEmptyStop = openRouterEmptyStop
	case provider == sigma.ProviderDeepSeek || strings.Contains(host, "deepseek.com"):
		compat.reasoningFormat = sigma.OpenAICompletionsReasoningUnsupported
		compat.supportsStreamingUsage = true
		compat.supportsStrictTools = true
		compat.foldMidConversationDeveloperMessages = !strings.Contains(strings.ToLower(string(model.ID)), "flash")
	case provider == sigma.ProviderFireworks || strings.Contains(host, "fireworks.ai"):
		compat.reasoningFormat = sigma.OpenAICompletionsReasoningFireworks
		compat.supportsStreamingUsage = true
		compat.supportsStrictTools = true
		compat.supportsRequiredToolChoice = true
	case provider == sigma.ProviderMoonshotAI || provider == sigma.ProviderMoonshotAICN || strings.Contains(host, "api.moonshot."):
		compat.reasoningFormat = sigma.OpenAICompletionsReasoningDeepSeek
		compat.supportsReasoningEffort = false
		compat.supportsStreamingUsage = true
		compat.maxTokensField = sigma.OpenAICompletionsMaxTokens
	case provider == sigma.ProviderNVIDIA || host == "integrate.api.nvidia.com":
		compat.supportsReasoningEffort = false
		compat.supportsStreamingUsage = true
		compat.maxTokensField = sigma.OpenAICompletionsMaxTokens
	case provider == sigma.ProviderOpenCode || provider == sigma.ProviderOpenCodeGo || strings.Contains(host, "opencode.ai"):
		compat.reasoningFormat = sigma.OpenAICompletionsReasoningEffort
		compat.supportsStreamingUsage = true
		compat.supportsStrictTools = true
		compat.supportsRequiredToolChoice = true
		compat.maxTokensField = sigma.OpenAICompletionsMaxTokens
	case provider == sigma.ProviderTogether || strings.Contains(host, "together.ai"):
		compat.supportsStreamingUsage = true
	case provider == sigma.ProviderBaseten || host == "inference.baseten.co":
		compat.supportsReasoningEffort = false
		compat.supportsStreamingUsage = true
		compat.supportsStrictTools = true
		compat.supportsLongCacheRetention = false
		// Baseten's prompt cache is per replica, so a session's requests must
		// reach the same one.
		compat.supportsSessionAffinity = true
	case provider == sigma.ProviderCerebras || strings.Contains(host, "cerebras.ai"):
		compat.supportsStreamingUsage = true
	case provider == sigma.ProviderXAI || hostWithinDomain(host, "x.ai"):
		compat.supportsReasoningEffort = false
		compat.supportsStreamingUsage = true
		compat.supportsStrictTools = true
		compat.supportsRequiredToolChoice = true
		compat.maxTokensField = sigma.OpenAICompletionsMaxCompletionTokens
	case provider == sigma.ProviderAntLing || host == "api.ant-ling.com":
		compat.reasoningFormat = sigma.OpenAICompletionsReasoningDeepSeek
		compat.supportsReasoningEffort = false
		compat.supportsStreamingUsage = true
		compat.supportsStrictTools = true
		compat.maxTokensField = sigma.OpenAICompletionsMaxTokens
	case providerText == "z.ai" || providerText == "zai" || provider == sigma.ProviderZAICodingCN ||
		hostWithinDomain(host, "z.ai") || host == "open.bigmodel.cn":
		compat.supportsStreamingUsage = true
		compat.supportsStrictTools = true
	case provider == sigma.ProviderCloudflareWorkersAI || host == "api.cloudflare.com":
		compat.supportsStreamingUsage = true
		compat.supportsStrictTools = true
	case providerText == "cloudflare" || strings.Contains(host, "workers-ai") || strings.Contains(host, "cloudflare.com"):
		compat.supportsStreamingUsage = true
	// Groq checks generated tool arguments against the schema without
	// constraining them, so a strict schema turns an omitted optional argument
	// into a 400 instead of a null.
	case provider == sigma.ProviderGroq || host == "api.groq.com":
		compat.supportsStreamingUsage = true
	case provider == sigma.ProviderHuggingFace || host == "router.huggingface.co":
		compat.supportsStreamingUsage = true
		compat.supportsStrictTools = true
	case provider == sigma.ProviderXiaomi || provider == sigma.ProviderXiaomiTokenPlanCN ||
		provider == sigma.ProviderXiaomiTokenPlanAMS || provider == sigma.ProviderXiaomiTokenPlanSGP ||
		hostWithinDomain(host, "xiaomimimo.com"):
		compat.supportsStreamingUsage = true
		compat.supportsStrictTools = true
	case provider == sigma.ProviderQwenTokenPlan || provider == sigma.ProviderQwenTokenPlanIndividual ||
		provider == sigma.ProviderQwenTokenPlanCN || provider == sigma.ProviderQwenTokenPlanIndividualCN ||
		hostWithinDomain(host, "qwencloudapi.com") || hostWithinDomain(host, "qianwenaiapi.com"):
		compat.supportsStreamingUsage = true
		compat.supportsStrictTools = true
	case strings.Contains(host, "ai-gateway.vercel.sh") || strings.Contains(host, "gateway.ai.vercel.com"):
		compat.supportsStreamingUsage = true
		compat.vercelAIGatewayRouting = &sigma.VercelAIGatewayRoutingPreference{}
	case isLocalHost(host):
		compat.supportsStreamingUsage = true
	default:
		// Unknown custom endpoints default to requesting streaming usage;
		// known providers keep their explicit per-branch settings.
		compat.supportsStreamingUsage = true
	}
	if supported, ok := model.ProviderMetadata["supportsMidConvoSystemMessages"].(bool); ok {
		compat.foldMidConversationDeveloperMessages = !supported
	}
	return compat
}

func conservativeCompletionsCompat() completionsCompat {
	return completionsCompat{
		reasoningFormat:                  sigma.OpenAICompletionsReasoningUnsupported,
		supportsReasoningEffort:          true,
		supportsRequiredToolChoice:       true,
		supportsFinishReason:             true,
		supportsJSONSchemaResponseFormat: true,
		maxTokensField:                   sigma.OpenAICompletionsMaxTokens,
		cacheControlFormat:               sigma.OpenAICompletionsCacheControlUnsupported,
		supportsMessageCacheControl:      true,
		supportsLongCacheRetention:       true,
	}
}

func supportOverride(defaultValue bool, override sigma.OpenAICompatSupport) bool {
	switch override {
	case sigma.OpenAICompatSupported:
		return true
	case sigma.OpenAICompatUnsupported:
		return false
	default:
		return defaultValue
	}
}

func baseURLHost(baseURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

// hostWithinDomain reports whether host is domain or one of its subdomains, so
// short domains such as x.ai do not match look-alike hosts.
func hostWithinDomain(host string, domain string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func isLocalHost(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0":
		return true
	default:
		return strings.HasSuffix(host, ".local")
	}
}

func addOpenAICompatibleModelHeaders(req *http.Request, model sigma.Model) {
	for key, value := range openAICompatibleModelHeaders(model) {
		// Empty catalog values, such as OpenRouter's placeholder attribution
		// headers, must not replace headers configured on the provider.
		if unsafeCredentialHeader(key) || value == "" {
			continue
		}
		req.Header.Set(key, value)
	}
}

func openAICompatibleModelHeaders(model sigma.Model) map[string]string {
	raw, ok := model.ProviderMetadata[sigma.MetadataOpenAICompatibleHeaders]
	if !ok {
		raw = model.ProviderMetadata["headers"]
	}
	switch headers := raw.(type) {
	case map[string]string:
		return headerutil.Merge(nil, headers)
	case map[string]any:
		copied := make(map[string]string, len(headers))
		for key, value := range headers {
			text, ok := value.(string)
			if !ok {
				continue
			}
			copied[key] = text
		}
		return headerutil.Merge(nil, copied)
	default:
		return nil
	}
}

func unsafeCredentialHeader(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "authorization", "proxy-authorization":
		return true
	default:
		return false
	}
}

func routingMap(value any) map[string]any {
	switch v := value.(type) {
	case nil:
		return nil
	case *sigma.OpenRouterRoutingPreference:
		if v == nil {
			return nil
		}
	case *sigma.VercelAIGatewayRoutingPreference:
		if v == nil {
			return nil
		}
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
