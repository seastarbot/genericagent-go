// Package agent implements the core agent loop for GenericAgent.
// The loop is approximately 100 lines, matching the original Python design.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/genericagent-go/genericagent/internal/llm"
	"github.com/genericagent-go/genericagent/internal/skill"
	"github.com/genericagent-go/genericagent/internal/tools"
)

// Handler provides tool dispatch and lifecycle callbacks.
type Handler struct {
	Registry      *tools.Registry
	WorkingMemory *tools.WorkingMemoryTool
	SkillManager  *skill.Manager
	History       []string
	MaxTurns      int
	CurrentTurn   int
	DoneHooks     []string
}

// Config holds agent configuration.
type Config struct {
	SystemPrompt string
	MaxTurns     int
	Verbose      bool
	Cwd          string
}

// Run executes the agent loop. This is the core ~100-line loop.
func Run(ctx context.Context, provider llm.Provider, config Config, handler *Handler, userInput string) (string, error) {
	messages := []llm.Message{
		{Role: llm.RoleSystem, Content: config.SystemPrompt},
		{Role: llm.RoleUser, Content: userInput},
	}

	// Build tool definitions from registry
	toolDefs := buildToolDefs(handler.Registry)

	turn := 0
	handler.MaxTurns = config.MaxTurns

	for turn < handler.MaxTurns {
		turn++
		handler.CurrentTurn = turn

		// Reset tool descriptions every 10 turns to avoid context bloat
		if turn%10 == 0 {
			toolDefs = buildToolDefs(handler.Registry)
		}

		// Call LLM
		response, streamCh, err := provider.Chat(ctx, messages, toolDefs)
		if err != nil {
			return "", fmt.Errorf("LLM call failed: %w", err)
		}

		// Drain stream (consume output)
		var fullContent strings.Builder
		for chunk := range streamCh {
			fullContent.WriteString(chunk)
		}

		// Parse tool calls
		toolCalls := response.ToolCalls
		if len(toolCalls) == 0 {
			// No tool calls - agent is done
			handler.History = append(handler.History, fmt.Sprintf("[Agent]: %s", fullContent.String()))
			return fullContent.String(), nil
		}

		// Execute each tool call
		var toolResults []llm.Message
		var nextPrompts []string
		shouldExit := false

		for i, tc := range toolCalls {
			toolName := tc.Function.Name
			var args map[string]any
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
				args = map[string]any{"_raw": tc.Function.Arguments}
			}
			args["_index"] = float64(i)

			if toolName == "no_tool" {
				continue
			}

			// Dispatch tool
			outcome, err := handler.Registry.Dispatch(ctx, toolName, args, fullContent.String())
			if err != nil {
				return "", fmt.Errorf("tool dispatch error: %w", err)
			}

			if outcome.ShouldExit {
				shouldExit = true
				break
			}

			if outcome.NextPrompt != "" {
				nextPrompts = append(nextPrompts, outcome.NextPrompt)
			}

			// Format tool result for LLM
			if outcome.Data != nil && toolName != "no_tool" {
				dataStr := formatData(outcome.Data)
				toolResults = append(toolResults, llm.Message{
					Role:       llm.RoleTool,
					Content:    dataStr,
					ToolCallID: tc.ID,
					Name:       toolName,
				})
			}
		}

		if shouldExit || len(nextPrompts) == 0 {
			// Check done hooks
			if len(handler.DoneHooks) > 0 && !shouldExit {
				hook := handler.DoneHooks[0]
				handler.DoneHooks = handler.DoneHooks[1:]
				nextPrompts = append(nextPrompts, hook)
			} else {
				break
			}
		}

		// Build next message with tool results
		// Add assistant message with tool calls
		messages = append(messages, llm.Message{
			Role:      llm.RoleAssistant,
			Content:   fullContent.String(),
			ToolCalls: toolCalls,
		})

		// Add tool results
		messages = append(messages, toolResults...)

		// Add user message with next prompt
		nextPrompt := strings.Join(nextPrompts, "\n")
		messages = append(messages, llm.Message{
			Role:    llm.RoleUser,
			Content: nextPrompt,
		})

		handler.History = append(handler.History,
			fmt.Sprintf("[Turn %d] %s", turn, fullContent.String()),
		)
	}

	return "", fmt.Errorf("max turns exceeded (%d)", handler.MaxTurns)
}

// buildToolDefs converts the registry tools to LLM tool definitions.
func buildToolDefs(registry *tools.Registry) []llm.ToolDef {
	// Built-in tool schemas
	schemas := []struct {
		Name        string
		Description string
		Parameters  string
	}{
		{
			Name:        "code_run",
			Description: "Execute code. Prefer python. Use script param or reply code block.",
			Parameters:  `{"type":"object","properties":{"script":{"type":"string"},"type":{"type":"string","enum":["python","bash"],"default":"python"},"timeout":{"type":"integer","default":60},"cwd":{"type":"string"}}}`,
		},
		{
			Name:        "file_read",
			Description: "Read file with line numbers. Read before modify.",
			Parameters:  `{"type":"object","properties":{"path":{"type":"string"},"start":{"type":"integer"},"count":{"type":"integer","default":200},"keyword":{"type":"string"},"show_linenos":{"type":"boolean","default":true}}}`,
		},
		{
			Name:        "file_patch",
			Description: "Replace unique old_content with new_content in file.",
			Parameters:  `{"type":"object","properties":{"path":{"type":"string"},"old_content":{"type":"string"},"new_content":{"type":"string"}}}`,
		},
		{
			Name:        "file_write",
			Description: "Create/overwrite/append files. Place content in <file_content> tag.",
			Parameters:  `{"type":"object","properties":{"path":{"type":"string"},"mode":{"type":"string","enum":["overwrite","append","prepend"],"default":"overwrite"}}}`,
		},
		{
			Name:        "web_scan",
			Description: "Get simplified HTML and tab list from browser.",
			Parameters:  `{"type":"object","properties":{"tabs_only":{"type":"boolean"},"switch_tab_id":{"type":"string"},"text_only":{"type":"boolean"}}}`,
		},
		{
			Name:        "web_execute_js",
			Description: "Execute JavaScript in browser. Use ```javascript blocks.",
			Parameters:  `{"type":"object","properties":{"script":{"type":"string"},"save_to_file":{"type":"string"},"no_monitor":{"type":"boolean"},"switch_tab_id":{"type":"string"}}}`,
		},
		{
			Name:        "update_working_checkpoint",
			Description: "Update working memory for long tasks.",
			Parameters:  `{"type":"object","properties":{"key_info":{"type":"string"},"related_sop":{"type":"string"}}}`,
		},
		{
			Name:        "ask_user",
			Description: "Ask user a question when blocked.",
			Parameters:  `{"type":"object","properties":{"question":{"type":"string"},"candidates":{"type":"array","items":{"type":"string"}}}}`,
		},
		{
			Name:        "start_long_term_update",
			Description: "Start long-term memory crystallization.",
			Parameters:  `{"type":"object","properties":{}}`,
		},
	}

	defs := make([]llm.ToolDef, len(schemas))
	for i, s := range schemas {
		defs[i] = llm.ToolDef{
			Type: "function",
			Function: llm.FuncDef{
				Name:        s.Name,
				Description: s.Description,
				Parameters:  json.RawMessage(s.Parameters),
			},
		}
	}
	return defs
}

func formatData(data any) string {
	switch v := data.(type) {
	case string:
		return v
	case map[string]any, []any:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprintf("%v", v)
		}
		return string(b)
	default:
		return fmt.Sprintf("%v", v)
	}
}
