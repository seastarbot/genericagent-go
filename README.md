# GenericAgent Go

> Go rewrite of [lsdefine/GenericAgent](https://github.com/lsdefine/GenericAgent) — a minimal, self-evolving autonomous agent framework.

## What is GenericAgent?

GenericAgent is a minimal autonomous agent framework. Its core is just ~3K lines of code. Through 9 atomic tools + a ~100-line Agent Loop, it grants any LLM system-level control over a local computer — covering browser, terminal, filesystem, keyboard/mouse input, screen vision, and mobile devices (ADB).

**Design philosophy: don't preload skills — evolve them.**

Every time GenericAgent solves a new task, it automatically crystallizes the execution path into a skill for direct reuse later. The longer you use it, the more skills accumulate — forming a skill tree that belongs entirely to you.

## This Go Rewrite

This is a clean Go rewrite of the original Python project. It maintains the same core architecture while following idiomatic Go patterns:

- **Concurrency-safe** — goroutines + mutexes instead of Python threading
- **Explicit error handling** — no silent failures
- **Clean package structure** — `internal/` layout with clear boundaries
- **Zero external dependencies** for core functionality (only stdlib)

### Project Structure

```
genericagent-go/
├── cmd/genericagent/
│   └── main.go              # Entry point, CLI, config
├── internal/
│   ├── agent/
│   │   └── loop.go          # Core Agent Loop (~100 lines)
│   ├── tools/
│   │   ├── registry.go      # Tool registration & dispatch
│   │   ├── builtin.go       # 7 built-in tools
│   │   └── browser.go       # Browser tools (web_scan, web_execute_js)
│   ├── skill/
│   │   └── skill.go         # Skill crystallization system
│   └── llm/
│       └── provider.go      # LLM provider abstraction
├── go.mod
└── README.md
```

### 9 Atomic Tools

| Tool | Description |
|------|-------------|
| `code_run` | Execute Python/Bash scripts with timeout |
| `file_read` | Read files with line numbers and keyword search |
| `file_patch` | Targeted string replacement in files |
| `file_write` | Create/overwrite/append files |
| `web_scan` | Get simplified HTML and tab list from browser |
| `web_execute_js` | Execute JavaScript in browser |
| `update_working_checkpoint` | Short-term working memory |
| `ask_user` | Interrupt to ask user a question |
| `start_long_term_update` | Trigger skill crystallization |

### Supported LLM Providers

- **OpenAI-compatible** — GPT-4o, GPT-4, etc.
- **Anthropic Claude** — Claude 3.5 Sonnet, Claude 3 Opus, etc.
- Any OpenAI-compatible API (Kimi, MiniMax, GLM, etc.)

## Quick Start

### 1. Install

```bash
go install github.com/genericagent-go/genericagent/cmd/genericagent@latest
```

Or build from source:

```bash
git clone https://github.com/your-org/genericagent-go.git
cd genericagent-go
go build -o genericagent ./cmd/genericagent
```

### 2. Configure

Create `~/.genericagent/config.json`:

```json
{
  "providers": [
    {
      "provider": "openai",
      "api_key": "sk-...",
      "base_url": "https://api.openai.com",
      "model": "gpt-4o"
    }
  ]
}
```

Or use environment variables:

```bash
export OPENAI_API_KEY="sk-..."
export OPENAI_MODEL="gpt-4o"
```

### 3. Run

```bash
# Interactive mode
genericagent

# Task mode (file I/O)
genericagent --task mytask --input "Read my WeChat messages"

# Verbose mode
genericagent --verbose
```

## How It Works

1. **Agent Loop** (~100 lines): Sends messages to LLM, receives tool calls, executes tools, feeds results back
2. **Tool Dispatch**: Registry pattern with `do_` prefix convention
3. **Skill Crystallization**: When a task is completed, the execution path is saved as a reusable skill
4. **Working Memory**: Checkpoint system prevents info loss in long tasks

## Differences from Python Original

| Aspect | Python Original | Go Rewrite |
|--------|----------------|------------|
| Flow control | Generators (yield) | Channels + callbacks |
| Tool dispatch | Dynamic `getattr` | Registry pattern |
| Concurrency | threading + queue | goroutines + mutex |
| Browser bridge | TMWebDriver (WebSocket) | HTTP bridge client |
| Dependencies | requests, bottle, etc. | stdlib only |
| Error handling | Try/except | Explicit error returns |

## License

MIT License — same as the original GenericAgent project.

## Credits

- Original project: [lsdefine/GenericAgent](https://github.com/lsdefine/GenericAgent)
- Technical Report: [arXiv:2604.17091](https://arxiv.org/abs/2604.17091)

---

# GenericAgent Go（Go 重写版）

> 基于 [lsdefine/GenericAgent](https://github.com/lsdefine/GenericAgent) 的 Go 语言重写——一个极简的、自我进化的自主 Agent 框架。

## 什么是 GenericAgent？

GenericAgent 是一个极简的自主 Agent 框架。核心代码仅约 3,000 行。通过 9 个原子工具 + 一个约 100 行的 Agent Loop，它赋予任何 LLM 对本地计算机的系统级控制能力——覆盖浏览器、终端、文件系统、键盘鼠标输入、屏幕视觉和移动设备（ADB）。

**设计哲学：不要预加载技能——让技能自我进化。**

每次 GenericAgent 解决一个新任务时，它会自动将执行路径结晶为一个可复用的 skill。使用时间越长，积累的 skill 越多——形成一棵完全属于你自己的技能树。

## Go 重写版特点

这是原版 Python 项目的干净 Go 重写。保持相同的核心架构，同时遵循地道的 Go 风格：

- **并发安全** — goroutine + mutex 替代 Python threading
- **显式错误处理** — 没有静默失败
- **清晰的包结构** — `internal/` 布局，边界清晰
- **核心功能零外部依赖** — 仅使用标准库

### 项目结构

```
genericagent-go/
├── cmd/genericagent/
│   └── main.go              # 入口、CLI、配置
├── internal/
│   ├── agent/
│   │   └── loop.go          # 核心 Agent Loop（~100 行）
│   ├── tools/
│   │   ├── registry.go      # 工具注册和分发
│   │   ├── builtin.go       # 7 个内置工具
│   │   └── browser.go       # 浏览器工具
│   ├── skill/
│   │   └── skill.go         # Skill 结晶系统
│   └── llm/
│       └── provider.go      # LLM Provider 抽象
├── go.mod
└── README.md
```

### 快速开始

```bash
# 构建
go build -o genericagent ./cmd/genericagent

# 配置
export OPENAI_API_KEY="sk-..."
export OPENAI_MODEL="gpt-4o"

# 交互模式
./genericagent

# 任务模式
./genericagent --task mytask --input "帮我读取微信消息"
```

## License

MIT License
