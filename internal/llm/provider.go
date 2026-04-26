// Package llm provides LLM provider abstraction for GenericAgent.
// Supports OpenAI-compatible APIs and Anthropic Claude.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Role constants for chat messages.
const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// Message represents a chat message.
type Message struct {
	Role       string        `json:"role"`
	Content    string        `json:"content,omitempty"`
	ToolCalls  []ToolCall    `json:"tool_calls,omitempty"`
	ToolCallID string        `json:"tool_call_id,omitempty"`
	Name       string        `json:"name,omitempty"`
	Blocks     []ContentBlock `json:"-"`
}

// ContentBlock represents a content block (text, tool_use, thinking).
type ContentBlock struct {
	Type      string            `json:"type"`
	Text      string            `json:"text,omitempty"`
	ID        string            `json:"id,omitempty"`
	Name      string            `json:"name,omitempty"`
	Input     map[string]any    `json:"input,omitempty"`
	Thinking  string            `json:"thinking,omitempty"`
}

// ToolCall represents an LLM tool call.
type ToolCall struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Function FuncCall `json:"function"`
}

// FuncCall represents the function part of a tool call.
type FuncCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolDef defines a tool for the LLM.
type ToolDef struct {
	Type     string     `json:"type"`
	Function FuncDef    `json:"function"`
}

// FuncDef defines a function tool.
type FuncDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// Response represents the LLM response.
type Response struct {
	Content   string     `json:"content"`
	ToolCalls []ToolCall `json:"tool_calls"`
	Blocks    []ContentBlock
}

// Provider is the interface for LLM providers.
type Provider interface {
	// Chat sends messages and returns a response. Streams text to the channel.
	Chat(ctx context.Context, messages []Message, tools []ToolDef) (*Response, <-chan string, error)
	// Name returns the provider/model name.
	Name() string
	// Model returns the model identifier.
	Model() string
}

// Config holds LLM provider configuration.
type Config struct {
	Provider  string `json:"provider"`  // "openai", "claude"
	APIKey    string `json:"api_key"`
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	Proxy     string `json:"proxy,omitempty"`
}

// OpenAIProvider implements OpenAI-compatible API.
type OpenAIProvider struct {
	config    Config
	client    *http.Client
	name      string
	lastTools string
	History   []Message // shared history across rotations
}

// NewOpenAIProvider creates a new OpenAI-compatible provider.
func NewOpenAIProvider(cfg Config) *OpenAIProvider {
	client := &http.Client{Timeout: 300 * time.Second}
	return &OpenAIProvider{
		config: cfg,
		client: client,
		name:   cfg.Model,
	}
}

func (p *OpenAIProvider) Name() string  { return p.name }
func (p *OpenAIProvider) Model() string { return p.config.Model }

// Chat implements the Provider interface for OpenAI-compatible APIs.
func (p *OpenAIProvider) Chat(ctx context.Context, messages []Message, tools []ToolDef) (*Response, <-chan string, error) {
	url := p.config.BaseURL
	if !strings.HasSuffix(url, "/") {
		url += "/"
	}
	url += "chat/completions"

	payload := map[string]any{
		"model":    p.config.Model,
		"messages": messages,
		"stream":   true,
	}
	if len(tools) > 0 {
		payload["tools"] = tools
	}
	if p.config.MaxTokens > 0 {
		payload["max_tokens"] = p.config.MaxTokens
	}
	// Add stream_options for usage tracking
	payload["stream_options"] = map[string]any{"include_usage": true}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.config.APIKey)
	req.Header.Set("Accept", "text/event-stream")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("send request: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
		return nil, nil, fmt.Errorf("API error %d: %s", resp.StatusCode, string(errBody))
	}

	streamCh := make(chan string, 64)
	result := &Response{}

	go func() {
		defer resp.Body.Close()
		defer close(streamCh)

		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 1024*1024), 1024*1024)

		tcBuf := make(map[int]*FuncCall)

		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			data := strings.TrimPrefix(line, "data: ")
			if data == "[DONE]" {
				break
			}

			var evt map[string]any
			if err := json.Unmarshal([]byte(data), &evt); err != nil {
				continue
			}

			choices, _ := evt["choices"].([]any)
			if len(choices) == 0 {
				continue
			}
			ch, _ := choices[0].(map[string]any)
			delta, _ := ch["delta"].(map[string]any)

			// Text content
			if content, ok := delta["content"].(string); ok && content != "" {
				result.Content += content
				select {
				case streamCh <- content:
				default:
				}
			}

			// Tool calls
			if tcs, ok := delta["tool_calls"].([]any); ok {
				for _, tc := range tcs {
					tcm, _ := tc.(map[string]any)
					idx, _ := tcm["index"].(float64)
					i := int(idx)
					if _, exists := tcBuf[i]; !exists {
						tcBuf[i] = &FuncCall{}
					}
					fn, _ := tcm["function"].(map[string]any)
					if name, ok := fn["name"].(string); ok && name != "" {
						tcBuf[i].Name = name
					}
					if args, ok := fn["arguments"].(string); ok {
						tcBuf[i].Arguments += args
					}
				}
			}
		}

		// Build tool calls from buffer
		for i := 0; i < len(tcBuf); i++ {
			if fc, ok := tcBuf[i]; ok && fc.Name != "" {
				args := parseToolArgs(fc.Arguments)
				result.ToolCalls = append(result.ToolCalls, ToolCall{
					ID:   fmt.Sprintf("call_%d", i),
					Type: "function",
					Function: FuncCall{
						Name:      fc.Name,
						Arguments: fc.Arguments,
					},
				})
				_ = args // parsed for validation
			}
		}
	}()

	return result, streamCh, nil
}

func parseToolArgs(raw string) map[string]any {
	if raw == "" {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return map[string]any{"_raw": raw}
	}
	return m
}

// ClaudeProvider implements Anthropic Claude API.
type ClaudeProvider struct {
	config Config
	client *http.Client
	name   string
	History []Message
}

// NewClaudeProvider creates a new Claude provider.
func NewClaudeProvider(cfg Config) *ClaudeProvider {
	client := &http.Client{Timeout: 300 * time.Second}
	return &ClaudeProvider{
		config: cfg,
		client: client,
		name:   cfg.Model,
	}
}

func (p *ClaudeProvider) Name() string  { return p.name }
func (p *ClaudeProvider) Model() string { return p.config.Model }

// Chat implements the Provider interface for Claude.
func (p *ClaudeProvider) Chat(ctx context.Context, messages []Message, tools []ToolDef) (*Response, <-chan string, error) {
	url := p.config.BaseURL
	if url == "" {
		url = "https://api.anthropic.com"
	}
	if !strings.HasSuffix(url, "/") {
		url += "/"
	}
	url += "v1/messages"

	// Convert tools to Claude format
	var claudeTools []map[string]any
	for _, t := range tools {
		claudeTools = append(claudeTools, map[string]any{
			"name":        t.Function.Name,
			"description": t.Function.Description,
			"input_schema": t.Function.Parameters,
		})
	}

	// Separate system message
	var system string
	var msgs []map[string]any
	for _, m := range messages {
		if m.Role == RoleSystem {
			system = m.Content
			continue
		}
		msg := map[string]any{"role": m.Role, "content": m.Content}
		msgs = append(msgs, msg)
	}

	payload := map[string]any{
		"model":      p.config.Model,
		"max_tokens": 8192,
		"messages":   msgs,
		"stream":     true,
	}
	if system != "" {
		payload["system"] = system
	}
	if len(claudeTools) > 0 {
		payload["tools"] = claudeTools
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", p.config.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("send request: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
		return nil, nil, fmt.Errorf("API error %d: %s", resp.StatusCode, string(errBody))
	}

	streamCh := make(chan string, 64)
	result := &Response{}

	go func() {
		defer resp.Body.Close()
		defer close(streamCh)

		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 1024*1024), 1024*1024)

		var currentBlock *ContentBlock
		var toolJSON strings.Builder

		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			data := strings.TrimPrefix(line, "data: ")
			if data == "[DONE]" {
				break
			}

			var evt map[string]any
			if err := json.Unmarshal([]byte(data), &evt); err != nil {
				continue
			}

			evtType, _ := evt["type"].(string)

			switch evtType {
			case "content_block_start":
				cb, _ := evt["content_block"].(map[string]any)
				cbType, _ := cb["type"].(string)
				switch cbType {
				case "text":
					currentBlock = &ContentBlock{Type: "text"}
				case "tool_use":
					currentBlock = &ContentBlock{
						Type: "tool_use",
						ID:   cb["id"].(string),
						Name: cb["name"].(string),
					}
					toolJSON.Reset()
				}

			case "content_block_delta":
				delta, _ := evt["delta"].(map[string]any)
				deltaType, _ := delta["type"].(string)
				switch deltaType {
				case "text_delta":
					if text, ok := delta["text"].(string); ok && currentBlock != nil {
						currentBlock.Text += text
						result.Content += text
						select {
						case streamCh <- text:
						default:
						}
					}
				case "input_json_delta":
					if pj, ok := delta["partial_json"].(string); ok {
						toolJSON.WriteString(pj)
					}
				}

			case "content_block_stop":
				if currentBlock != nil {
					if currentBlock.Type == "tool_use" {
						var input map[string]any
						if err := json.Unmarshal([]byte(toolJSON.String()), &input); err != nil {
							input = map[string]any{"_raw": toolJSON.String()}
						}
						currentBlock.Input = input
						result.ToolCalls = append(result.ToolCalls, ToolCall{
							ID:   currentBlock.ID,
							Type: "function",
							Function: FuncCall{
								Name:      currentBlock.Name,
								Arguments: toolJSON.String(),
							},
						})
					}
					result.Blocks = append(result.Blocks, *currentBlock)
					currentBlock = nil
				}
			}
		}
	}()

	return result, streamCh, nil
}
