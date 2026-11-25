package claudemessages

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
)

const (
	webSearchMaxUsesLow    = 1
	webSearchMaxUsesMedium = 5
	webSearchMaxUsesHigh   = 10
)

type openRouterRequestReasoning struct {
	Enabled   *bool  `json:"enabled,omitempty"`
	Effort    string `json:"effort,omitempty"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	Exclude   bool   `json:"exclude,omitempty"`
}

func ClaudeMessagesRequestToOpenAIChat(ctx context.Context, claudeRequest dto.ClaudeRequest, info convmeta.Meta) (*dto.GeneralOpenAIRequest, error) {
	openAIRequest := dto.GeneralOpenAIRequest{
		Model:       claudeRequest.Model,
		Temperature: claudeRequest.Temperature,
	}
	if claudeRequest.MaxTokens != nil {
		openAIRequest.MaxTokens = kitutil.GetPointer(*claudeRequest.MaxTokens)
	}
	if claudeRequest.TopP != nil {
		openAIRequest.TopP = kitutil.GetPointer(*claudeRequest.TopP)
	}
	if claudeRequest.TopK != nil {
		openAIRequest.TopK = kitutil.GetPointer(*claudeRequest.TopK)
	}
	if claudeRequest.Stream != nil {
		openAIRequest.Stream = kitutil.GetPointer(*claudeRequest.Stream)
	}
	reasoningIntent, effectiveEffort, err := claudeRequestReasoningIntent(ctx, &claudeRequest, info)
	if err != nil {
		return nil, reasoning.AsClientError(err)
	}

	options := convmeta.OptionsOf(info)
	isOpenRouter := options.OpenRouterDialect
	requiresStringAssistantContent := false
	if isOpenRouter {
		if effort := claudeRequest.GetEfforts(); effort != "" {
			effortBytes, _ := kitutil.Marshal(effort)
			openAIRequest.Verbosity = effortBytes
		}
		if !reasoningIntent.IsEmpty() {
			var reasoningConfig openRouterRequestReasoning
			disabled := reasoningIntent.Mode == reasoning.ModeDisabled || reasoningIntent.Effort == reasoning.EffortNone
			enabled := !disabled
			reasoningConfig.Enabled = &enabled
			if enabled && reasoningIntent.BudgetTokens != nil && reasoningIntent.Mode != reasoning.ModeAdaptive {
				reasoningConfig = openRouterRequestReasoning{
					Enabled:   &enabled,
					MaxTokens: *reasoningIntent.BudgetTokens,
				}
			} else if enabled {
				reasoningConfig.Effort = string(reasoning.EffectiveEffort(reasoningIntent))
			}
			if reasoningIntent.IncludeThoughts != nil {
				reasoningConfig.Exclude = !*reasoningIntent.IncludeThoughts
			}
			reasoningJSON, err := kitutil.Marshal(reasoningConfig)
			if err != nil {
				return nil, fmt.Errorf("failed to marshal reasoning: %w", err)
			}
			openAIRequest.Reasoning = reasoningJSON
		}
	} else {
		if err := reasoning.ApplyToOpenAIChat(&openAIRequest, reasoningIntent); err != nil {
			return nil, reasoning.AsClientError(err)
		}
		if info != nil {
			// Keep the outgoing -thinking suffix so a cascaded downstream
			// new-api can recover reasoning intent from the model name. This
			// is an emission-side policy, not converter-side suffix parsing.
			thinkingSuffix := "-thinking"
			if strings.HasSuffix(info.GetOriginModelName(), thinkingSuffix) &&
				!strings.HasSuffix(openAIRequest.Model, thinkingSuffix) {
				openAIRequest.Model = openAIRequest.Model + thinkingSuffix
			}
		}
		shortModel := strings.ToLower(openAIRequest.Model[strings.LastIndex(openAIRequest.Model, "/")+1:])
		switch {
		case shortModel == "deepseek-v4-flash" || shortModel == "deepseek-v4-pro" || shortModel == "kimi-k3":
			requiresStringAssistantContent = true
			openAIRequest.ReasoningConversion = nil
			openAIRequest.ReasoningEffort = ""
			if shortModel != "kimi-k3" && claudeRequest.Thinking != nil {
				switch claudeRequest.Thinking.Type {
				case "enabled", "adaptive":
					openAIRequest.THINKING = json.RawMessage(`{"type":"enabled"}`)
				case "disabled":
					openAIRequest.THINKING = json.RawMessage(`{"type":"disabled"}`)
				default:
					return nil, reasoning.AsClientError(fmt.Errorf("unsupported thinking type: %q", claudeRequest.Thinking.Type))
				}
			}
			if shortModel == "kimi-k3" || claudeRequest.Thinking == nil || claudeRequest.Thinking.Type != "disabled" {
				effort := claudeRequest.GetEfforts()
				if effort == "medium" || effort == "xhigh" {
					effort = "high"
				}
				openAIRequest.ReasoningEffort = effort
				effectiveEffort = reasoning.Effort(effort)
			} else {
				effectiveEffort = reasoning.EffortNone
			}
		case strings.HasPrefix(shortModel, "gpt-4"):
			openAIRequest.ReasoningEffort = ""
		}
	}
	if info != nil && effectiveEffort != "" {
		info.SetReasoningEffort(string(effectiveEffort))
	}

	if len(claudeRequest.StopSequences) == 1 {
		openAIRequest.Stop = claudeRequest.StopSequences[0]
	} else if len(claudeRequest.StopSequences) > 1 {
		openAIRequest.Stop = claudeRequest.StopSequences
	}

	tools, _ := kitutil.Any2Type[[]dto.Tool](claudeRequest.Tools)
	openAITools := make([]dto.ToolCallRequest, 0)
	for _, claudeTool := range tools {
		openAITool := dto.ToolCallRequest{
			Type: "function",
			Function: dto.FunctionRequest{
				Name:        claudeTool.Name,
				Description: claudeTool.Description,
				Parameters:  claudeTool.InputSchema,
				Strict:      claudeTool.Strict,
			},
		}
		openAITools = append(openAITools, openAITool)
	}
	openAIRequest.Tools = openAITools
	if claudeRequest.ToolChoice != nil {
		rawChoice, err := kitutil.Marshal(claudeRequest.ToolChoice)
		if err != nil {
			return nil, reasoning.AsClientError(fmt.Errorf("invalid tool_choice: %w", err))
		}
		trimmedChoice := strings.TrimSpace(string(rawChoice))
		if trimmedChoice != "" && trimmedChoice != "null" {
			if !strings.HasPrefix(trimmedChoice, "{") {
				return nil, reasoning.AsClientError(fmt.Errorf("invalid tool_choice: expected object"))
			}
			var choice struct {
				Type                   string `json:"type"`
				Name                   string `json:"name"`
				DisableParallelToolUse *bool  `json:"disable_parallel_tool_use"`
			}
			if err := kitutil.Unmarshal(rawChoice, &choice); err != nil {
				return nil, reasoning.AsClientError(fmt.Errorf("invalid tool_choice: %w", err))
			}
			switch choice.Type {
			case "auto", "none":
				openAIRequest.ToolChoice = choice.Type
			case "any":
				openAIRequest.ToolChoice = "required"
			case "tool":
				if choice.Name == "" {
					return nil, reasoning.AsClientError(fmt.Errorf("tool_choice.name is required for type tool"))
				}
				openAIRequest.ToolChoice = map[string]any{
					"type":     "function",
					"function": map[string]string{"name": choice.Name},
				}
			default:
				return nil, reasoning.AsClientError(fmt.Errorf("unsupported tool_choice type: %q", choice.Type))
			}
			if choice.DisableParallelToolUse != nil && choice.Type != "none" {
				openAIRequest.ParallelTooCalls = kitutil.GetPointer(!*choice.DisableParallelToolUse)
			}
		}
	}

	openAIMessages := make([]dto.Message, 0)
	mergeInlineSystem := options.Claude.MergeInlineSystemMessage
	inlineSystem := ""
	if mergeInlineSystem {
		inlineParts := make([]string, 0, len(claudeRequest.Messages))
		for _, m := range claudeRequest.Messages {
			if m.Role != "system" {
				continue
			}
			if m.IsStringContent() {
				if text := m.GetStringContent(); text != "" {
					inlineParts = append(inlineParts, text)
				}
				continue
			}
			contents, err := m.ParseContent()
			if err != nil {
				return nil, err
			}
			for _, c := range contents {
				if c.Type != "text" && c.Type != "input_text" {
					continue
				}
				if text := c.GetText(); text != "" {
					inlineParts = append(inlineParts, text)
				}
			}
		}
		inlineSystem = strings.Join(inlineParts, "\n")
	}

	if claudeRequest.System != nil {
		if claudeRequest.IsStringSystem() && claudeRequest.GetStringSystem() != "" {
			openAIMessage := dto.Message{
				Role: "system",
			}
			openAIMessage.SetStringContent(joinClaudeSystemText(claudeRequest.GetStringSystem(), inlineSystem))
			openAIMessages = append(openAIMessages, openAIMessage)
			inlineSystem = ""
		} else {
			systems := claudeRequest.ParseSystem()
			if len(systems) > 0 {
				openAIMessage := dto.Message{
					Role: "system",
				}
				isOpenRouterClaude := isOpenRouter && strings.HasPrefix(convmeta.UpstreamModelName(info), "anthropic/claude")
				if isOpenRouterClaude {
					systemMediaMessages := make([]dto.MediaContent, 0, len(systems)+1)
					for _, system := range systems {
						message := dto.MediaContent{
							Type:         "text",
							Text:         system.GetText(),
							CacheControl: system.CacheControl,
						}
						systemMediaMessages = append(systemMediaMessages, message)
					}
					if inlineSystem != "" {
						systemMediaMessages = append(systemMediaMessages, dto.MediaContent{
							Type: "text",
							Text: inlineSystem,
						})
					}
					openAIMessage.SetMediaContent(systemMediaMessages)
				} else {
					var systemStr strings.Builder
					for _, system := range systems {
						if system.Text != nil {
							systemStr.WriteString(*system.Text)
						}
					}
					openAIMessage.SetStringContent(joinClaudeSystemText(systemStr.String(), inlineSystem))
				}
				openAIMessages = append(openAIMessages, openAIMessage)
				inlineSystem = ""
			}
		}
	}
	if inlineSystem != "" {
		sysMsg := dto.Message{Role: "system"}
		sysMsg.SetStringContent(inlineSystem)
		openAIMessages = append(openAIMessages, sysMsg)
	}

	type unnamedToolResult struct {
		index int
		id    string
	}
	toolNames := make(map[string]string)
	var unnamedToolResults []unnamedToolResult
	for messageIndex, claudeMessage := range claudeRequest.Messages {
		if mergeInlineSystem && claudeMessage.Role == "system" {
			continue
		}
		openAIMessage := dto.Message{
			Role: claudeMessage.Role,
		}
		if claudeMessage.IsStringContent() {
			openAIMessage.SetStringContent(claudeMessage.GetStringContent())
		} else {
			content, err := claudeMessage.ParseContent()
			if err != nil {
				return nil, err
			}
			var toolCalls []dto.ToolCallRequest
			mediaMessages := make([]dto.MediaContent, 0, len(content))
			var textBuilder strings.Builder
			textOnly := true

			for blockIndex, mediaMsg := range content {
				if _, exists := toolNames[mediaMsg.Id]; !exists {
					toolNames[mediaMsg.Id] = mediaMsg.Name
				}
				switch mediaMsg.Type {
				case "thinking":
					if mediaMsg.Thinking != nil {
						openAIMessage.ReasoningContent = kitutil.GetPointer(openAIMessage.GetReasoningContent() + *mediaMsg.Thinking)
					}
				case "text", "input_text":
					text := mediaMsg.GetText()
					textBuilder.WriteString(text)
					cacheControl := mediaMsg.CacheControl
					if requiresStringAssistantContent && claudeMessage.Role == "assistant" {
						cacheControl = nil
					}
					if len(cacheControl) > 0 {
						textOnly = false
					}
					message := dto.MediaContent{
						Type:         "text",
						Text:         text,
						CacheControl: cacheControl,
					}
					mediaMessages = append(mediaMessages, message)
				case "image":
					textOnly = false
					url := claudeImageSourceURL(mediaMsg.Source)
					if url == "" {
						sourceType := ""
						if mediaMsg.Source != nil {
							sourceType = mediaMsg.Source.Type
						}
						convdiag.Add(ctx, types.ConversionDiagnostic{
							Code:     "unsupported_media_source",
							Path:     fmt.Sprintf("messages[%d].content[%d].source", messageIndex, blockIndex),
							Message:  fmt.Sprintf("OpenAI Chat Completions cannot reference a Claude image with source type %q; the image was omitted", sourceType),
							Severity: types.ConversionDiagnosticError,
						})
						continue
					}
					mediaMessages = append(mediaMessages, dto.MediaContent{
						Type:     "image_url",
						ImageUrl: &dto.MessageImageUrl{Url: url},
					})
				case "document":
					if mediaMsg.Source != nil && mediaMsg.Source.Type == "text" {
						// A plain-text document keeps its content as a Chat text part.
						docText := kitutil.Interface2String(mediaMsg.Source.Data)
						textBuilder.WriteString(docText)
						mediaMessages = append(mediaMessages, dto.MediaContent{Type: "text", Text: docText})
						continue
					}
					textOnly = false
					if mediaMsg.Source == nil || mediaMsg.Source.Type != "base64" || mediaMsg.Source.MediaType != "application/pdf" {
						sourceType, mediaType := "", ""
						if mediaMsg.Source != nil {
							sourceType, mediaType = mediaMsg.Source.Type, mediaMsg.Source.MediaType
						}
						convdiag.Add(ctx, types.ConversionDiagnostic{
							Code:     "unsupported_media_source",
							Path:     fmt.Sprintf("messages[%d].content[%d].source", messageIndex, blockIndex),
							Message:  fmt.Sprintf("OpenAI Chat Completions carries only base64 PDF and plain-text documents, not a %q source of type %q; the document was omitted", sourceType, mediaType),
							Severity: types.ConversionDiagnosticError,
						})
						continue
					}
					mediaMessages = append(mediaMessages, dto.MediaContent{
						Type: dto.ContentTypeFile,
						File: &dto.MessageFile{
							FileName: "document.pdf",
							FileData: "data:application/pdf;base64," + kitutil.Interface2String(mediaMsg.Source.Data),
						},
					})
				case "tool_use":
					toolCall := dto.ToolCallRequest{
						ID:   mediaMsg.Id,
						Type: "function",
						Function: dto.FunctionRequest{
							Name:      mediaMsg.Name,
							Arguments: requestToJSONString(mediaMsg.Input),
						},
					}
					toolCalls = append(toolCalls, toolCall)
				case "tool_result":
					toolName := mediaMsg.Name
					if toolName == "" {
						unnamedToolResults = append(unnamedToolResults, unnamedToolResult{index: len(openAIMessages), id: mediaMsg.ToolUseId})
					}
					oaiToolMessage := dto.Message{
						Role:       "tool",
						Name:       &toolName,
						ToolCallId: mediaMsg.ToolUseId,
					}
					if mediaMsg.IsStringContent() {
						oaiToolMessage.SetStringContent(mediaMsg.GetStringContent())
					} else {
						content, media := claudeToolResultToChat(mediaMsg.ParseMediaContent())
						oaiToolMessage.SetStringContent(content)
						if len(media) > 0 {
							textOnly = false
						}
						// A Chat tool message only carries text. Images from the tool result
						// join the user message this Claude message becomes, which lands right
						// after the tool batch and keeps the tool messages contiguous.
						mediaMessages = append(mediaMessages, media...)
					}
					openAIMessages = append(openAIMessages, oaiToolMessage)
				}
			}

			if len(toolCalls) > 0 {
				openAIMessage.SetToolCalls(toolCalls)
			}
			if len(mediaMessages) > 0 {
				if textOnly {
					openAIMessage.SetStringContent(textBuilder.String())
				} else {
					openAIMessage.SetMediaContent(mediaMessages)
				}
			}
		}
		if len(openAIMessage.ParseContent()) > 0 || len(openAIMessage.ToolCalls) > 0 || openAIMessage.ReasoningContent != nil {
			openAIMessages = append(openAIMessages, openAIMessage)
		}
	}
	for _, result := range unnamedToolResults {
		*openAIMessages[result.index].Name = toolNames[result.id]
	}

	openAIRequest.Messages = openAIMessages
	return &openAIRequest, nil
}

// claudeToolResultToChat maps a structured tool_result content array onto Chat Completions,
// where a tool message may only carry text. Text blocks stay on the tool message and image
// blocks come back in Chat shape for the caller to place on the following user message;
// stringifying them instead would hand base64 image data to the upstream text tokenizer.
// Arrays holding any other block type keep the historical stringified form so nothing is lost.
func claudeToolResultToChat(blocks []dto.ClaudeMediaMessage) (string, []dto.MediaContent) {
	texts := make([]string, 0, len(blocks))
	media := make([]dto.MediaContent, 0, len(blocks))
	for _, block := range blocks {
		switch {
		case block.Type == "text" || block.Type == "input_text":
			if text := block.GetText(); text != "" {
				texts = append(texts, text)
			}
		case block.Type == "image":
			url := claudeImageSourceURL(block.Source)
			if url == "" {
				return requestToJSONString(blocks), nil
			}
			media = append(media, dto.MediaContent{Type: "image_url", ImageUrl: &dto.MessageImageUrl{Url: url}})
		default:
			return requestToJSONString(blocks), nil
		}
	}
	switch {
	case len(texts) == 0 && len(media) == 0:
		return requestToJSONString(blocks), nil
	case len(texts) == 0:
		// Upstreams reject empty tool content; the images ride on the following user message.
		return "[image]", media
	default:
		return strings.Join(texts, "\n"), media
	}
}

// claudeImageSourceURL is the Chat image_url for a Claude image source: a data
// URL for base64 data or the URL of a url source. Other sources, such as Files
// API references, have no Chat equivalent and yield "".
func claudeImageSourceURL(source *dto.ClaudeMessageSource) string {
	if source == nil || source.Type == "file" {
		return ""
	}
	if source.Url != "" {
		return source.Url
	}
	data := kitutil.Interface2String(source.Data)
	if data == "" {
		return ""
	}
	return fmt.Sprintf("data:%s;base64,%s", source.MediaType, data)
}

func joinClaudeSystemText(base, extra string) string {
	if base == "" {
		return extra
	}
	if extra == "" {
		return base
	}
	return base + "\n" + extra
}

func requestToJSONString(v any) string {
	b, err := kitutil.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
