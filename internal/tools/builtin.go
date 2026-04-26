package tools

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CodeRunTool executes Python or bash scripts.
type CodeRunTool struct {
	Cwd         string
	StopSignal  chan struct{}
	mu          sync.Mutex
	runningProc *exec.Cmd
}

func (t *CodeRunTool) Name() string { return "code_run" }

func (t *CodeRunTool) Execute(ctx context.Context, args map[string]any, responseText string) (*Outcome, error) {
	codeType, _ := args["type"].(string)
	if codeType == "" {
		codeType = "python"
	}
	code, _ := args["script"].(string)
	if code == "" {
		code = extractCodeBlock(responseText, codeType)
	}
	if code == "" {
		return &Outcome{Data: map[string]any{"status": "error", "msg": "code missing"}}, nil
	}

	timeout := 60
	if t, ok := args["timeout"].(float64); ok {
		timeout = int(t)
	}
	cwd := t.Cwd
	if c, ok := args["cwd"].(string); ok && c != "" {
		cwd = filepath.Join(t.Cwd, c)
	}

	var cmd *exec.Cmd
	var tmpFile string

	switch codeType {
	case "python", "py":
		f, err := os.CreateTemp("", "*.ai.py")
		if err != nil {
			return &Outcome{Data: map[string]any{"status": "error", "msg": err.Error()}}, nil
		}
		tmpFile = f.Name()
		f.WriteString(code)
		f.Close()
		cmd = exec.CommandContext(ctx, "python3", "-X", "utf8", "-u", tmpFile)
	case "bash", "sh", "shell":
		cmd = exec.CommandContext(ctx, "bash", "-c", code)
	default:
		return &Outcome{Data: map[string]any{"status": "error", "msg": "unsupported type: " + codeType}}, nil
	}

	if cwd != "" {
		cmd.Dir = cwd
	}

	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stdout

	t.mu.Lock()
	t.runningProc = cmd
	t.mu.Unlock()

	defer func() {
		t.mu.Lock()
		t.runningProc = nil
		t.mu.Unlock()
		if tmpFile != "" {
			os.Remove(tmpFile)
		}
	}()

	// Start process with timeout
	done := make(chan error, 1)
	go func() {
		done <- cmd.Run()
	}()

	select {
	case err := <-done:
		output := stdout.String()
		status := "success"
		exitCode := 0
		if err != nil {
			status = "error"
			if exitErr, ok := err.(*exec.ExitError); ok {
				exitCode = exitErr.ExitCode()
			} else {
				exitCode = -1
			}
		}
		return &Outcome{
			Data: map[string]any{
				"status":    status,
				"stdout":    smartFormat(output, 10000),
				"exit_code": exitCode,
			},
			NextPrompt: "\n",
		}, nil

	case <-time.After(time.Duration(timeout) * time.Second):
		t.mu.Lock()
		if t.runningProc != nil {
			t.runningProc.Process.Kill()
		}
		t.mu.Unlock()
		return &Outcome{
			Data: map[string]any{"status": "error", "msg": "timeout after " + fmt.Sprintf("%d", timeout) + "s"},
		}, nil

	case <-t.StopSignal:
		t.mu.Lock()
		if t.runningProc != nil {
			t.runningProc.Process.Kill()
		}
		t.mu.Unlock()
		return &Outcome{
			Data: map[string]any{"status": "error", "msg": "stopped by user"},
		}, nil
	}
}

func extractCodeBlock(text, codeType string) string {
	langMap := map[string]string{
		"python":     "python|py",
		"bash":       "bash|sh|shell",
		"powershell": "powershell|ps1|pwsh",
	}
	lang := langMap[codeType]
	if lang == "" {
		lang = codeType
	}

	// Find last matching code block
	lines := strings.Split(text, "\n")
	var blocks []string
	var current strings.Builder
	inBlock := false
	blockLang := ""

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") && !inBlock {
			inBlock = true
			blockLang = strings.TrimPrefix(trimmed, "```")
			blockLang = strings.TrimSpace(blockLang)
			current.Reset()
			continue
		}
		if trimmed == "```" && inBlock {
			inBlock = false
			if matchesLang(blockLang, lang) {
				blocks = append(blocks, current.String())
			}
			continue
		}
		if inBlock {
			current.WriteString(line)
			current.WriteString("\n")
		}
	}

	if len(blocks) > 0 {
		return strings.TrimSpace(blocks[len(blocks)-1])
	}
	return ""
}

func matchesLang(blockLang, pattern string) bool {
	for _, p := range strings.Split(pattern, "|") {
		if strings.EqualFold(strings.TrimSpace(p), blockLang) {
			return true
		}
	}
	return false
}

// FileReadTool reads file contents with line numbers.
type FileReadTool struct {
	Cwd string
}

func (t *FileReadTool) Name() string { return "file_read" }

func (t *FileReadTool) Execute(ctx context.Context, args map[string]any, responseText string) (*Outcome, error) {
	path, _ := args["path"].(string)
	if path == "" {
		return &Outcome{Data: map[string]any{"status": "error", "msg": "path required"}}, nil
	}

	absPath := resolvePath(t.Cwd, path)
	start := 1
	if s, ok := args["start"].(float64); ok {
		start = int(s)
	}
	count := 200
	if c, ok := args["count"].(float64); ok {
		count = int(c)
	}
	keyword, _ := args["keyword"].(string)
	showLineNos := true
	if sln, ok := args["show_linenos"].(bool); ok {
		showLineNos = sln
	}

	file, err := os.Open(absPath)
	if err != nil {
		return &Outcome{Data: map[string]any{"status": "error", "msg": err.Error()}}, nil
	}
	defer file.Close()

	var lines []string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		if lineNum < start {
			continue
		}
		if len(lines) >= count {
			break
		}
		lines = append(lines, scanner.Text())
	}

	// Keyword search
	if keyword != "" {
		file.Seek(0, 0)
		scanner2 := bufio.NewScanner(file)
		scanner2.Buffer(make([]byte, 1024*1024), 1024*1024)
		kw := strings.ToLower(keyword)
		var contextLines []string
		found := false
		ln := 0
		for scanner2.Scan() {
			ln++
			if ln < start {
				continue
			}
			line := scanner2.Text()
			if !found && strings.Contains(strings.ToLower(line), kw) {
				found = true
				lines = append(contextLines, line)
				// Read remaining
				remaining := count - len(contextLines) - 1
				for i := 0; i < remaining && scanner2.Scan(); i++ {
					lines = append(lines, scanner2.Text())
				}
				break
			}
			if !found {
				contextLines = append(contextLines, line)
				if len(contextLines) > count/3 {
					contextLines = contextLines[1:]
				}
			}
		}
	}

	// Format output
	var result strings.Builder
	result.WriteString(fmt.Sprintf("[FILE] %s\n", absPath))
	for i, line := range lines {
		ln := start + i
		if showLineNos {
			result.WriteString(fmt.Sprintf("%d|%s\n", ln, line))
		} else {
			result.WriteString(line + "\n")
		}
	}

	return &Outcome{
		Data:       result.String(),
		NextPrompt: "\n",
	}, nil
}

// FilePatchTool performs targeted string replacement in files.
type FilePatchTool struct {
	Cwd string
}

func (t *FilePatchTool) Name() string { return "file_patch" }

func (t *FilePatchTool) Execute(ctx context.Context, args map[string]any, responseText string) (*Outcome, error) {
	path, _ := args["path"].(string)
	oldContent, _ := args["old_content"].(string)
	newContent, _ := args["new_content"].(string)

	if path == "" || oldContent == "" {
		return &Outcome{Data: map[string]any{"status": "error", "msg": "path and old_content required"}}, nil
	}

	absPath := resolvePath(t.Cwd, path)
	data, err := os.ReadFile(absPath)
	if err != nil {
		return &Outcome{Data: map[string]any{"status": "error", "msg": err.Error()}}, nil
	}

	content := string(data)
	count := strings.Count(content, oldContent)
	if count == 0 {
		return &Outcome{Data: map[string]any{
			"status": "error",
			"msg":   "old_content not found in file",
		}}, nil
	}
	if count > 1 {
		return &Outcome{Data: map[string]any{
			"status": "error",
			"msg":   fmt.Sprintf("found %d matches, need unique match", count),
		}}, nil
	}

	updated := strings.Replace(content, oldContent, newContent, 1)
	if err := os.WriteFile(absPath, []byte(updated), 0644); err != nil {
		return &Outcome{Data: map[string]any{"status": "error", "msg": err.Error()}}, nil
	}

	return &Outcome{
		Data:       map[string]any{"status": "success", "msg": "patch applied"},
		NextPrompt: "\n",
	}, nil
}

// FileWriteTool creates or overwrites files.
type FileWriteTool struct {
	Cwd string
}

func (t *FileWriteTool) Name() string { return "file_write" }

func (t *FileWriteTool) Execute(ctx context.Context, args map[string]any, responseText string) (*Outcome, error) {
	path, _ := args["path"].(string)
	mode, _ := args["mode"].(string)
	if mode == "" {
		mode = "overwrite"
	}

	if path == "" {
		return &Outcome{Data: map[string]any{"status": "error", "msg": "path required"}}, nil
	}

	absPath := resolvePath(t.Cwd, path)

	// Extract content from response (look for <file_content> or code block)
	content := extractFileContent(responseText)
	if content == "" {
		return &Outcome{Data: map[string]any{"status": "error", "msg": "no file content found in response"}}, nil
	}

	// Ensure directory exists
	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return &Outcome{Data: map[string]any{"status": "error", "msg": err.Error()}}, nil
	}

	switch mode {
	case "append":
		f, err := os.OpenFile(absPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			return &Outcome{Data: map[string]any{"status": "error", "msg": err.Error()}}, nil
		}
		f.WriteString(content)
		f.Close()
	case "prepend":
		existing, _ := os.ReadFile(absPath)
		combined := content + string(existing)
		os.WriteFile(absPath, []byte(combined), 0644)
	default: // overwrite
		os.WriteFile(absPath, []byte(content), 0644)
	}

	return &Outcome{
		Data:       map[string]any{"status": "success", "msg": fmt.Sprintf("file %s: %s", mode, absPath)},
		NextPrompt: "\n",
	}, nil
}

func extractFileContent(text string) string {
	// Try <file_content> tag
	start := strings.Index(text, "<file_content")
	if start != -1 {
		// Find the closing >
		tagEnd := strings.Index(text[start:], ">")
		if tagEnd != -1 {
			contentStart := start + tagEnd + 1
			end := strings.Index(text[contentStart:], "</file_content>")
			if end != -1 {
				return strings.TrimSpace(text[contentStart : contentStart+end])
			}
		}
	}

	// Try code block
	lines := strings.Split(text, "\n")
	var content strings.Builder
	inBlock := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") && !inBlock {
			inBlock = true
			continue
		}
		if trimmed == "```" && inBlock {
			break
		}
		if inBlock {
			content.WriteString(line)
			content.WriteString("\n")
		}
	}

	return strings.TrimSpace(content.String())
}

// AskUserTool interrupts to ask the user a question.
type AskUserTool struct {
	AskFunc func(question string, candidates []string) (string, error)
}

func (t *AskUserTool) Name() string { return "ask_user" }

func (t *AskUserTool) Execute(ctx context.Context, args map[string]any, responseText string) (*Outcome, error) {
	question, _ := args["question"].(string)
	if question == "" {
		question = "请提供输入："
	}
	var candidates []string
	if c, ok := args["candidates"].([]any); ok {
		for _, v := range c {
			if s, ok := v.(string); ok {
				candidates = append(candidates, s)
			}
		}
	}

	if t.AskFunc != nil {
		answer, err := t.AskFunc(question, candidates)
		if err != nil {
			return &Outcome{Data: map[string]any{"status": "error", "msg": err.Error()}}, nil
		}
		return &Outcome{
			Data:       map[string]any{"status": "success", "answer": answer},
			NextPrompt: answer,
		}, nil
	}

	return &Outcome{
		Data: map[string]any{
			"status":     "INTERRUPT",
			"intent":     "HUMAN_INTERVENTION",
			"question":   question,
			"candidates": candidates,
		},
		ShouldExit: true,
	}, nil
}

// WorkingMemoryTool manages the working checkpoint (short-term memory).
type WorkingMemoryTool struct {
	Memory map[string]string
	mu     sync.RWMutex
}

func NewWorkingMemory() *WorkingMemoryTool {
	return &WorkingMemoryTool{
		Memory: make(map[string]string),
	}
}

func (t *WorkingMemoryTool) Name() string { return "update_working_checkpoint" }

func (t *WorkingMemoryTool) Execute(ctx context.Context, args map[string]any, responseText string) (*Outcome, error) {
	keyInfo, _ := args["key_info"].(string)
	relatedSOP, _ := args["related_sop"].(string)

	t.mu.Lock()
	defer t.mu.Unlock()

	if keyInfo != "" {
		t.Memory["key_info"] = keyInfo
	}
	if relatedSOP != "" {
		t.Memory["related_sop"] = relatedSOP
	}

	return &Outcome{
		Data:       map[string]any{"status": "success", "msg": "working memory updated"},
		NextPrompt: "\n",
	}, nil
}

func (t *WorkingMemoryTool) GetMemory() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	var parts []string
	for k, v := range t.Memory {
		parts = append(parts, fmt.Sprintf("[%s] %s", k, v))
	}
	return strings.Join(parts, "\n")
}

// LongTermUpdateTool triggers long-term memory crystallization.
type LongTermUpdateTool struct {
	Callback func() error
}

func (t *LongTermUpdateTool) Name() string { return "start_long_term_update" }

func (t *LongTermUpdateTool) Execute(ctx context.Context, args map[string]any, responseText string) (*Outcome, error) {
	if t.Callback != nil {
		if err := t.Callback(); err != nil {
			return &Outcome{Data: map[string]any{"status": "error", "msg": err.Error()}}, nil
		}
	}
	return &Outcome{
		Data:       map[string]any{"status": "success", "msg": "long-term memory update started"},
		NextPrompt: "\n",
	}, nil
}

// Helper functions

func resolvePath(cwd, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(cwd, path)
}

func smartFormat(data string, maxLen int) string {
	if len(data) <= maxLen {
		return data
	}
	half := maxLen / 2
	return data[:half] + "\n\n...[truncated]...\n\n" + data[len(data)-half:]
}

// Ensure all tools implement the Tool interface.
var (
	_ Tool = (*CodeRunTool)(nil)
	_ Tool = (*FileReadTool)(nil)
	_ Tool = (*FilePatchTool)(nil)
	_ Tool = (*FileWriteTool)(nil)
	_ Tool = (*AskUserTool)(nil)
	_ Tool = (*WorkingMemoryTool)(nil)
	_ Tool = (*LongTermUpdateTool)(nil)
)
