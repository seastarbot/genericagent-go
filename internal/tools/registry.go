// Package tools provides the tool registry and execution framework for GenericAgent.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
)

// Outcome represents the result of a tool execution.
type Outcome struct {
	Data       any    `json:"data,omitempty"`
	NextPrompt string `json:"-"`
	ShouldExit bool   `json:"-"`
}

// Tool is the interface that all tools must implement.
type Tool interface {
	// Name returns the tool name matching the schema.
	Name() string
	// Execute runs the tool with the given arguments and returns an outcome.
	Execute(ctx context.Context, args map[string]any, responseText string) (*Outcome, error)
}

// BeforeFunc is called before tool execution.
type BeforeFunc func(toolName string, args map[string]any, responseText string) error

// AfterFunc is called after tool execution.
type AfterFunc func(toolName string, args map[string]any, responseText string, result *Outcome) error

// Registry manages tool registration and dispatch.
type Registry struct {
	mu       sync.RWMutex
	tools    map[string]Tool
	beforeFn BeforeFunc
	afterFn  AfterFunc
}

// NewRegistry creates a new tool registry.
func NewRegistry() *Registry {
	return &Registry{
		tools: make(map[string]Tool),
	}
}

// Register adds a tool to the registry.
func (r *Registry) Register(t Tool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[t.Name()] = t
}

// SetBeforeFunc sets the pre-execution callback.
func (r *Registry) SetBeforeFunc(fn BeforeFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.beforeFn = fn
}

// SetAfterFunc sets the post-execution callback.
func (r *Registry) SetAfterFunc(fn AfterFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.afterFn = fn
}

// Dispatch executes a tool by name.
func (r *Registry) Dispatch(ctx context.Context, toolName string, args map[string]any, responseText string) (*Outcome, error) {
	r.mu.RLock()
	t, ok := r.tools[toolName]
	beforeFn := r.beforeFn
	afterFn := r.afterFn
	r.mu.RUnlock()

	if !ok {
		return &Outcome{
			NextPrompt: fmt.Sprintf("未知工具: %s", toolName),
		}, nil
	}

	if beforeFn != nil {
		if err := beforeFn(toolName, args, responseText); err != nil {
			return nil, fmt.Errorf("before callback: %w", err)
		}
	}

	outcome, err := t.Execute(ctx, args, responseText)
	if err != nil {
		return &Outcome{
			Data:       map[string]any{"status": "error", "msg": err.Error()},
			NextPrompt: "\n",
		}, nil
	}

	if afterFn != nil {
		if err := afterFn(toolName, args, responseText, outcome); err != nil {
			return nil, fmt.Errorf("after callback: %w", err)
		}
	}

	return outcome, nil
}

// ToolNames returns all registered tool names.
func (r *Registry) ToolNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	return names
}

// LoadToolSchemas loads tool definitions from embedded or file-based JSON.
func LoadToolSchemas(data []byte) ([]ToolDef, error) {
	var tools []ToolDef
	if err := json.Unmarshal(data, &tools); err != nil {
		return nil, fmt.Errorf("parse tool schemas: %w", err)
	}
	return tools, nil
}

// ToolDef mirrors the OpenAI function tool definition format.
type ToolDef struct {
	Type     string  `json:"type"`
	Function FuncDef `json:"function"`
}

// FuncDef defines a function tool.
type FuncDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}
