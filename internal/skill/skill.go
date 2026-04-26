// Package skill provides the skill crystallization system for GenericAgent.
// When the agent solves a new task, it automatically saves the execution path
// as a reusable skill for future similar tasks.
package skill

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Skill represents a crystallized execution path.
type Skill struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Steps       []Step            `json:"steps"`
	Tools       []string          `json:"tools"`
	Tags        []string          `json:"tags"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	UsageCount  int               `json:"usage_count"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// Step represents a single step in a skill's execution path.
type Step struct {
	Action    string         `json:"action"`
	Tool      string         `json:"tool,omitempty"`
	Args      map[string]any `json:"args,omitempty"`
	Condition string         `json:"condition,omitempty"`
}

// Manager handles skill storage, retrieval, and crystallization.
type Manager struct {
	mu       sync.RWMutex
	skills   map[string]*Skill
	skillDir string
}

// NewManager creates a new skill manager.
func NewManager(skillDir string) (*Manager, error) {
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		return nil, fmt.Errorf("create skill dir: %w", err)
	}

	m := &Manager{
		skills:   make(map[string]*Skill),
		skillDir: skillDir,
	}

	// Load existing skills
	if err := m.loadAll(); err != nil {
		return nil, fmt.Errorf("load skills: %w", err)
	}

	return m, nil
}

// Crystallize saves a new skill from an execution trace.
func (m *Manager) Crystallize(name, description string, steps []Step, tools []string, tags []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	skill := &Skill{
		Name:        name,
		Description: description,
		Steps:       steps,
		Tools:       tools,
		Tags:        tags,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}

	m.skills[name] = skill
	return m.saveSkill(skill)
}

// Find searches for skills matching the query.
func (m *Manager) Find(query string) []*Skill {
	m.mu.RLock()
	defer m.mu.RUnlock()

	query = strings.ToLower(query)
	var matches []*Skill

	for _, skill := range m.skills {
		if strings.Contains(strings.ToLower(skill.Name), query) ||
			strings.Contains(strings.ToLower(skill.Description), query) {
			matches = append(matches, skill)
		}
	}

	// Sort by usage count (most used first)
	sort.Slice(matches, func(i, j int) bool {
		return matches[i].UsageCount > matches[j].UsageCount
	})

	return matches
}

// Get retrieves a skill by name.
func (m *Manager) Get(name string) (*Skill, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.skills[name]
	return s, ok
}

// IncrementUsage increments the usage count for a skill.
func (m *Manager) IncrementUsage(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.skills[name]; ok {
		s.UsageCount++
		s.UpdatedAt = time.Now()
		m.saveSkill(s)
	}
}

// List returns all skills.
func (m *Manager) List() []*Skill {
	m.mu.RLock()
	defer m.mu.RUnlock()

	skills := make([]*Skill, 0, len(m.skills))
	for _, s := range m.skills {
		skills = append(skills, s)
	}
	sort.Slice(skills, func(i, j int) bool {
		return skills[i].UsageCount > skills[j].UsageCount
	})
	return skills
}

func (m *Manager) saveSkill(skill *Skill) error {
	data, err := json.MarshalIndent(skill, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(m.skillDir, skill.Name+".json")
	return os.WriteFile(path, data, 0644)
}

func (m *Manager) loadAll() error {
	entries, err := os.ReadDir(m.skillDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(m.skillDir, entry.Name()))
		if err != nil {
			continue
		}
		var skill Skill
		if err := json.Unmarshal(data, &skill); err != nil {
			continue
		}
		m.skills[skill.Name] = &skill
	}
	return nil
}
