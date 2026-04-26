package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// BrowserSession represents a connected browser tab.
type BrowserSession struct {
	ID        string
	URL       string
	Title     string
	Type      string // "ws", "http", "ext_ws"
	Connected time.Time
	Active    bool
}

// BrowserDriver manages browser connections via WebSocket/HTTP bridge.
type BrowserDriver struct {
	mu             sync.RWMutex
	sessions       map[string]*BrowserSession
	defaultSession string
	latestSession  string
	httpURL        string
	isRemote       bool
}

// NewBrowserDriver creates a new browser driver.
func NewBrowserDriver(host string, port int) *BrowserDriver {
	d := &BrowserDriver{
		sessions: make(map[string]*BrowserSession),
		httpURL:  fmt.Sprintf("http://%s:%d", host, port+1),
	}

	// Check if remote server is available
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", host, port+1), 2*time.Second)
	if err == nil {
		conn.Close()
		d.isRemote = true
	}

	return d
}

// WebScanTool gets simplified HTML content from the browser.
type WebScanTool struct {
	Driver *BrowserDriver
}

func (t *WebScanTool) Name() string { return "web_scan" }

func (t *WebScanTool) Execute(ctx context.Context, args map[string]any, responseText string) (*Outcome, error) {
	tabsOnly, _ := args["tabs_only"].(bool)
	switchTabID, _ := args["switch_tab_id"].(string)
	textOnly, _ := args["text_only"].(bool)

	if t.Driver == nil {
		return &Outcome{Data: map[string]any{"status": "error", "msg": "browser not initialized"}}, nil
	}

	if switchTabID != "" {
		t.Driver.mu.Lock()
		t.Driver.defaultSession = switchTabID
		t.Driver.mu.Unlock()
	}

	tabs := t.Driver.GetAllSessions()

	result := map[string]any{
		"status": "success",
		"metadata": map[string]any{
			"tabs_count": len(tabs),
			"tabs":       tabs,
		},
	}

	if tabsOnly {
		return &Outcome{Data: result, NextPrompt: "\n"}, nil
	}

	// Get page content via JS execution
	content, err := t.Driver.executeJSRemote("document.documentElement.outerHTML", 10)
	if err != nil {
		result["content"] = fmt.Sprintf("[error getting content: %v]", err)
	} else {
		if textOnly {
			content = stripHTML(content)
		}
		result["content"] = smartFormat(content, 35000)
	}

	return &Outcome{
		Data:       result,
		NextPrompt: "\n",
	}, nil
}

// WebExecuteJSTool executes JavaScript in the browser.
type WebExecuteJSTool struct {
	Driver *BrowserDriver
}

func (t *WebExecuteJSTool) Name() string { return "web_execute_js" }

func (t *WebExecuteJSTool) Execute(ctx context.Context, args map[string]any, responseText string) (*Outcome, error) {
	script, _ := args["script"].(string)
	if script == "" {
		script = extractCodeBlock(responseText, "javascript")
	}
	if script == "" {
		return &Outcome{Data: map[string]any{"status": "error", "msg": "script missing"}}, nil
	}

	switchTabID, _ := args["switch_tab_id"].(string)
	if switchTabID != "" {
		t.Driver.mu.Lock()
		t.Driver.defaultSession = switchTabID
		t.Driver.mu.Unlock()
	}

	timeout := 15.0
	if t, ok := args["timeout"].(float64); ok {
		timeout = t
	}

	result, err := t.Driver.executeJSRemote(script, timeout)
	if err != nil {
		return &Outcome{Data: map[string]any{"status": "error", "msg": err.Error()}}, nil
	}

	// Save to file if requested
	if saveTo, _ := args["save_to"].(string); saveTo != "" {
		if err := writeStringToFile(saveTo, result); err != nil {
			result += fmt.Sprintf("\n[save failed: %v]", err)
		} else {
			result += fmt.Sprintf("\n[saved to %s]", saveTo)
		}
	}

	return &Outcome{
		Data:       map[string]any{"js_return": smartFormat(result, 8000)},
		NextPrompt: "\n",
	}, nil
}

// GetAllSessions returns all active browser sessions.
func (d *BrowserDriver) GetAllSessions() []map[string]any {
	d.mu.RLock()
	defer d.mu.RUnlock()

	var sessions []map[string]any
	for _, s := range d.sessions {
		if s.Active {
			url := s.URL
			if len(url) > 50 {
				url = url[:50] + "..."
			}
			sessions = append(sessions, map[string]any{
				"id":  s.ID,
				"url": url,
			})
		}
	}
	return sessions
}

func (d *BrowserDriver) executeJSRemote(code string, timeout float64) (string, error) {
	if d.isRemote {
		return d.remoteExecute(code, timeout)
	}
	return "", fmt.Errorf("no browser connection")
}

func (d *BrowserDriver) remoteExecute(code string, timeout float64) (string, error) {
	payload := map[string]any{
		"cmd":     "execute_js",
		"code":    code,
		"timeout": fmt.Sprintf("%.0f", timeout),
	}

	body, _ := json.Marshal(payload)
	client := &http.Client{Timeout: time.Duration(timeout) * time.Second}
	resp, err := client.Post(d.httpURL+"/link", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return "", fmt.Errorf("connect to browser: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
	if err != nil {
		return "", fmt.Errorf("read response: %w", err)
	}

	var result struct {
		R struct {
			Data   any    `json:"data"`
			Error  string `json:"error"`
			Closed int    `json:"closed"`
		} `json:"r"`
	}

	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}

	if result.R.Error != "" {
		return "", fmt.Errorf("JS error: %s", result.R.Error)
	}

	return fmt.Sprintf("%v", result.R.Data), nil
}

func stripHTML(html string) string {
	result := html
	for {
		start := strings.Index(result, "<")
		if start == -1 {
			break
		}
		end := strings.Index(result[start:], ">")
		if end == -1 {
			break
		}
		result = result[:start] + result[start+end+1:]
	}
	return result
}

func writeStringToFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0644)
}
