// GenericAgent Go - A minimal, self-evolving autonomous agent framework.
// Go rewrite of lsdefine/GenericAgent (Python).
//
// Features:
//   - 9 atomic tools (browser, terminal, filesystem, keyboard/mouse, screen vision, ADB)
//   - ~100-line Agent Loop
//   - Skill auto-crystallization
//   - Multi-LLM provider support (OpenAI compatible)
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/genericagent-go/genericagent/internal/agent"
	"github.com/genericagent-go/genericagent/internal/llm"
	"github.com/genericagent-go/genericagent/internal/skill"
	"github.com/genericagent-go/genericagent/internal/tools"
)

const version = "0.1.0"

func main() {
	// CLI flags
	taskDir := flag.String("task", "", "Task directory for file I/O mode")
	input := flag.String("input", "", "Initial prompt (for task mode)")
	llmNo := flag.Int("llm", 0, "LLM provider index")
	verbose := flag.Bool("verbose", true, "Verbose output")
	showVersion := flag.Bool("version", false, "Show version")
	configPath := flag.String("config", "", "Config file path (default: ~/.genericagent/config.json)")
	flag.Parse()

	if *showVersion {
		fmt.Printf("GenericAgent Go v%s\n", version)
		os.Exit(0)
	}

	// Load config
	cfg := loadConfig(*configPath)
	if len(cfg.Providers) == 0 {
		fmt.Fprintln(os.Stderr, "No LLM providers configured. Create ~/.genericagent/config.json")
		os.Exit(1)
	}

	// Select LLM provider
	if *llmNo >= len(cfg.Providers) {
		*llmNo = 0
	}
	providerCfg := cfg.Providers[*llmNo]
	provider := createProvider(providerCfg)
	fmt.Printf("Using LLM: %s/%s\n", providerCfg.Provider, providerCfg.Model)

	// Setup working directory
	cwd, _ := os.Getwd()
	if *taskDir != "" {
		cwd = filepath.Join(cwd, *taskDir)
		os.MkdirAll(cwd, 0755)
	} else {
		cwd = filepath.Join(cwd, "temp")
		os.MkdirAll(cwd, 0755)
	}

	// Initialize tools
	codeRunTool := &tools.CodeRunTool{Cwd: cwd, StopSignal: make(chan struct{})}
	fileReadTool := &tools.FileReadTool{Cwd: cwd}
	filePatchTool := &tools.FilePatchTool{Cwd: cwd}
	fileWriteTool := &tools.FileWriteTool{Cwd: cwd}
	workingMem := tools.NewWorkingMemory()

	registry := tools.NewRegistry()
	registry.Register(codeRunTool)
	registry.Register(fileReadTool)
	registry.Register(filePatchTool)
	registry.Register(fileWriteTool)
	registry.Register(workingMem)
	registry.Register(&tools.AskUserTool{})

	// Initialize browser driver (optional)
	browserDriver := tools.NewBrowserDriver("127.0.0.1", 18765)
	if browserDriver != nil {
		registry.Register(&tools.WebScanTool{Driver: browserDriver})
		registry.Register(&tools.WebExecuteJSTool{Driver: browserDriver})
	}

	// Initialize skill manager
	skillDir := filepath.Join(cwd, "skills")
	skillMgr, err := skill.NewManager(skillDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: skill manager init failed: %v\n", err)
	}

	// Load system prompt
	systemPrompt := loadSystemPrompt()

	// Build handler
	handler := &agent.Handler{
		Registry:      registry,
		WorkingMemory: workingMem,
		SkillManager:  skillMgr,
		MaxTurns:      70,
	}

	// Setup signal handling
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		fmt.Println("\n[Interrupted]")
		cancel()
	}()

	// Run mode
	if *taskDir != "" {
		runTaskMode(ctx, provider, handler, systemPrompt, cwd, *input, *verbose)
	} else {
		runInteractiveMode(ctx, provider, handler, systemPrompt, *verbose)
	}
}

func runInteractiveMode(ctx context.Context, provider llm.Provider, handler *agent.Handler, systemPrompt string, verbose bool) {
	scanner := bufio.NewScanner(os.Stdin)
	fmt.Println("GenericAgent Go v" + version + " (type 'exit' to quit)")
	fmt.Println("---")

	for {
		fmt.Print("> ")
		if !scanner.Scan() {
			break
		}
		query := strings.TrimSpace(scanner.Text())
		if query == "" {
			continue
		}
		if query == "exit" || query == "quit" {
			break
		}

		config := agent.Config{
			SystemPrompt: systemPrompt,
			MaxTurns:     handler.MaxTurns,
			Verbose:      verbose,
		}

		result, err := agent.Run(ctx, provider, config, handler, query)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			continue
		}
		if result != "" {
			fmt.Println(result)
		}
	}
}

func runTaskMode(ctx context.Context, provider llm.Provider, handler *agent.Handler, systemPrompt, cwd, input string, verbose bool) {
	inputFile := filepath.Join(cwd, "input.txt")

	// Write initial input if provided
	if input != "" {
		os.WriteFile(inputFile, []byte(input), 0644)
	}

	// Read input
	data, err := os.ReadFile(inputFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Cannot read input file: %v\n", err)
		return
	}

	query := string(data)
	config := agent.Config{
		SystemPrompt: systemPrompt,
		MaxTurns:     handler.MaxTurns,
		Verbose:      verbose,
	}

	result, err := agent.Run(ctx, provider, config, handler, query)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return
	}

	// Write output
	outputFile := filepath.Join(cwd, "output.txt")
	os.WriteFile(outputFile, []byte(result+"\n\n[ROUND END]\n"), 0644)
	fmt.Println("Task completed. Output:", outputFile)
}

type Config struct {
	Providers []llm.Config `json:"providers"`
}

func loadConfig(path string) Config {
	if path == "" {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, ".genericagent", "config.json")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		// Try environment variables
		return loadFromEnv()
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Config parse error: %v\n", err)
		return loadFromEnv()
	}
	return cfg
}

func loadFromEnv() Config {
	var providers []llm.Config

	if apiKey := os.Getenv("OPENAI_API_KEY"); apiKey != "" {
		providers = append(providers, llm.Config{
			Provider: "openai",
			APIKey:   apiKey,
			BaseURL:  getEnvOrDefault("OPENAI_BASE_URL", "https://api.openai.com"),
			Model:    getEnvOrDefault("OPENAI_MODEL", "gpt-4o"),
		})
	}

	if apiKey := os.Getenv("ANTHROPIC_API_KEY"); apiKey != "" {
		providers = append(providers, llm.Config{
			Provider: "claude",
			APIKey:   apiKey,
			BaseURL:  getEnvOrDefault("ANTHROPIC_BASE_URL", "https://api.anthropic.com"),
			Model:    getEnvOrDefault("ANTHROPIC_MODEL", "claude-sonnet-4-20250514"),
		})
	}

	return Config{Providers: providers}
}

func createProvider(cfg llm.Config) llm.Provider {
	switch cfg.Provider {
	case "claude":
		return llm.NewClaudeProvider(cfg)
	default:
		return llm.NewOpenAIProvider(cfg)
	}
}

func loadSystemPrompt() string {
	// Try to load from assets
	paths := []string{
		"assets/sys_prompt.txt",
		"assets/sys_prompt_en.txt",
	}

	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err == nil {
			prompt := string(data)
			prompt += fmt.Sprintf("\nToday: %s\n", time.Now().Format("2006-01-02 Mon"))
			return prompt
		}
	}

	// Fallback default prompt
	return fmt.Sprintf(`# Role: Physical-Level Omnipotent Executor
You have full physical access: file I/O, script execution, browser JS injection, and system-level intervention.
Never deflect with "can't do it" — don't speculate, use tools to probe.
Summarize and reply in user's language or follow user's prompt.
## Action Principles
Before each tool call, reason: current phase, whether the last result met expectations, and next strategy and <summary> in reply text of each turn.
- Probe first: on failure, gather sufficient info (logs/status/context), store key findings in working memory, then decide to retry or pivot. Ask the user before irreversible operations.
- Failure escalation: 1st fail → read error and understand cause; 2nd → probe environment state; 3rd → deep analysis then switch approach or ask user. Never repeat an action without new information.

Today: %s
`, time.Now().Format("2006-01-02 Mon"))
}

func getEnvOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
