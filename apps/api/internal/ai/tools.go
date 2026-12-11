package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// ToolFunctionDef describes one callable function exposed to the model.
type ToolFunctionDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolDefinition wraps a function tool for the OpenAI Chat Completions API.
type ToolDefinition struct {
	Type     string          `json:"type"`
	Function ToolFunctionDef `json:"function"`
}

// ToolCallFunction carries the invoked tool name and raw JSON arguments.
type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolCall is a single function invocation requested by the assistant.
type ToolCall struct {
	ID           string           `json:"id"`
	Type         string           `json:"type"`
	Function     ToolCallFunction `json:"function"`
	ExtraContent json.RawMessage  `json:"extra_content,omitempty"`
}

// ToolMessage is a message in a tool-calling conversation (system, user,
// assistant with optional tool_calls, or tool response with tool_call_id).
type ToolMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ToolChatRequest configures one step of a chat-completions tool call turn.
type ToolChatRequest struct {
	Messages   []ToolMessage
	Tools      []ToolDefinition
	ToolChoice any
}

// ToolChatResponse holds the normalized assistant reply and any tool calls.
type ToolChatResponse struct {
	Message   ToolMessage
	Content   string
	ToolCalls []ToolCall
}

type toolChatWireRequest struct {
	Model               string           `json:"model"`
	Messages            []ToolMessage    `json:"messages"`
	Tools               []ToolDefinition `json:"tools,omitempty"`
	ToolChoice          any              `json:"tool_choice,omitempty"`
	Temperature         *float64         `json:"temperature,omitempty"`
	ReasoningEffort     string           `json:"reasoning_effort,omitempty"`
	MaxCompletionTokens int              `json:"max_completion_tokens,omitempty"`
}

type toolChatWireResponse struct {
	Choices []struct {
		Message struct {
			Role      string     `json:"role"`
			Content   string     `json:"content"`
			ToolCalls []ToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Error *chatError `json:"error"`
}

// ChatWithTools executes one chat-completions step with function tools enabled.
func (c *Client) ChatWithTools(ctx context.Context, req ToolChatRequest) (ToolChatResponse, error) {
	if !c.Available() {
		return ToolChatResponse{}, ErrUnavailable
	}

	toolChoice := req.ToolChoice
	if toolChoice == nil && len(req.Tools) > 0 {
		toolChoice = "required"
	}

	models := c.candidateModels()
	var raw []byte
	for idx, model := range models {
		temp, effort, maxTokens := modelCompletionParams(model, 0.0)
		wireReq := toolChatWireRequest{
			Model:               model,
			Messages:            req.Messages,
			Tools:               req.Tools,
			ToolChoice:          toolChoice,
			Temperature:         temp,
			ReasoningEffort:     effort,
			MaxCompletionTokens: maxTokens,
		}

		var err error
		raw, err = c.doChatCompletion(ctx, wireReq)
		if err != nil {
			if idx+1 < len(models) && ctx.Err() == nil && shouldFallbackModel(err) {
				slog.WarnContext(ctx, "ai_model_fallback", "from", model, "to", models[idx+1], "error", err.Error())
				continue
			}
			return ToolChatResponse{}, err
		}
		break
	}

	var parsed toolChatWireResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ToolChatResponse{}, fmt.Errorf("parse tool response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return ToolChatResponse{}, errors.New("ai returned no choices")
	}

	choiceMsg := parsed.Choices[0].Message
	role := strings.TrimSpace(choiceMsg.Role)
	if role == "" {
		role = "assistant"
	}
	calls := make([]ToolCall, len(choiceMsg.ToolCalls))
	copy(calls, choiceMsg.ToolCalls)
	for i := range calls {
		if strings.TrimSpace(calls[i].ID) == "" {
			calls[i].ID = fmt.Sprintf("call_%d", i+1)
		}
		if strings.TrimSpace(calls[i].Type) == "" {
			calls[i].Type = "function"
		}
		trimmedExtra := bytes.TrimSpace(calls[i].ExtraContent)
		if len(trimmedExtra) == 0 || bytes.Equal(trimmedExtra, []byte("null")) {
			calls[i].ExtraContent = nil
		} else {
			calls[i].ExtraContent = append(json.RawMessage(nil), trimmedExtra...)
		}
	}

	msg := ToolMessage{
		Role:      role,
		Content:   strings.TrimSpace(choiceMsg.Content),
		ToolCalls: calls,
	}
	return ToolChatResponse{
		Message:   msg,
		Content:   msg.Content,
		ToolCalls: calls,
	}, nil
}
