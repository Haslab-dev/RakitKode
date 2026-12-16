package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Haslab-dev/RakitKode/hooks"
	"github.com/Haslab-dev/RakitKode/llm"
)

func (m *Manager) loadSessions() {
	m.mu.Lock()
	defer m.mu.Unlock()

	// restored collects ids of sessions revived from disk so SessionStart
	// hooks can fire for them after the load completes.
	var restored []string

	loadSessionFile := func(filePath string) {
		data, rerr := os.ReadFile(filePath)
		if rerr != nil {
			return
		}
		var s Session
		if json.Unmarshal(data, &s) != nil || s.ID == "" {
			return
		}
		stateChanged := s.State != StateIdle
		s.State = StateIdle
		// Sessions persisted before CreatedAt existed default to their
		// last update time so ordering stays stable across reloads.
		if s.CreatedAt.IsZero() {
			s.CreatedAt = s.UpdatedAt
		}
		// Rebuild the system prompt so sessions created before the
		// prompt overhaul pick up style guidance and custom content.
		if !strings.Contains(s.SystemPrompt, "Response style") {
			s.SystemPrompt = buildSystemPrompt(s.RoleFilter, s.CustomPrompt, s.CustomRules)
		}
		// A journal means the previous process died mid-turn. Restore the
		// interrupted state; tools are never re-executed automatically.
		if m.applyJournal(&s) {
			stateChanged = true
		}
		if cleaned, sanitized := sanitizeRestoredMessages(s.Messages); sanitized {
			s.Messages = cleaned
			stateChanged = true
		}
		s.Gauge = llm.NewContextGauge(s.ContextTokens)
		m.sessions[s.ID] = &s
		if stateChanged {
			m.saveSessionLocked(s.ID)
		}
		restored = append(restored, s.ID)
	}

	// Current layout: one file per session under sessions/ or sessions/[project-name]/
	// (lazy-loadable, crash-safe, never rewrites unrelated sessions).
	dir := filepath.Join(filepath.Dir(m.storePath), "sessions")
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) > 0 {
		for _, e := range entries {
			if e.IsDir() {
				subEntries, serr := os.ReadDir(filepath.Join(dir, e.Name()))
				if serr == nil {
					for _, se := range subEntries {
						if !se.IsDir() && strings.HasSuffix(se.Name(), ".json") && se.Name() != "info.json" {
							loadSessionFile(filepath.Join(dir, e.Name(), se.Name()))
						}
					}
				}
				continue
			}
			if !strings.HasSuffix(e.Name(), ".json") || e.Name() == "info.json" {
				continue
			}
			loadSessionFile(filepath.Join(dir, e.Name()))
		}
		_ = os.Remove(m.storePath) // legacy single-file store, if any
		m.fireSessionStartLocked(restored, "load")
		return
	}

	// Legacy single-file store → migrate to sessions/.
	data, err := os.ReadFile(m.storePath)
	if err != nil {
		return
	}
	var list []*Session
	if json.Unmarshal(data, &list) != nil {
		return
	}
	kept := 0
	for _, s := range list {
		if s == nil || s.ID == "" {
			continue
		}
		// Fresh data only: drop any session whose messages aren't
		// block-shaped (legacy flat-format history from before the
		// agent engine rewrite is stale and not migrated).
		if !messagesAreBlockShaped(s.Messages) {
			continue
		}
		s.State = StateIdle
		if s.CreatedAt.IsZero() {
			s.CreatedAt = s.UpdatedAt
		}
		if !strings.Contains(s.SystemPrompt, "Response style") {
			s.SystemPrompt = buildSystemPrompt(s.RoleFilter, s.CustomPrompt, s.CustomRules)
		}
		m.sessions[s.ID] = s
		restored = append(restored, s.ID)
		kept++
	}
	// If nothing survived the block-shape filter, start fresh: drop the old
	// store. Otherwise write per-session files and remove the legacy blob.
	if kept == 0 && len(list) > 0 {
		m.sessions = make(map[string]*Session)
	}
	if kept >= 0 {
		m.saveSessionsLocked()
	}
	m.fireSessionStartLocked(restored, "load")
}

// fireSessionStartLocked launches SessionStart hooks for the given session
// ids on background goroutines. Must be called with m.mu held (it reads the
// hook runner directly); hooks.Run executes without any Manager locks.
func (m *Manager) fireSessionStartLocked(ids []string, source string) {
	hr := m.hookRunnerLocked()
	if hr == nil || !hr.Has(hooks.SessionStart) {
		return
	}
	for _, id := range ids {
		go hr.Run(context.Background(), hooks.SessionStart, "", map[string]any{
			"session_id": id,
			"source":     source,
		})
	}
}

// messagesAreBlockShaped reports whether every message uses the block-based
// content model (each non-empty message has a content array of blocks).
func messagesAreBlockShaped(msgs []AgentMessage) bool {
	for _, msg := range msgs {
		if len(msg.Content) == 0 {
			return false
		}
	}
	return true
}

func (m *Manager) saveSessionLocked(id string) {
	if m.storePath == "" {
		return
	}
	s, ok := m.sessions[id]
	if !ok {
		return
	}
	dir := filepath.Join(filepath.Dir(m.storePath), "sessions")
	_ = os.MkdirAll(dir, 0755)
	data, err := json.MarshalIndent(s, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(dir, s.ID+".json"), data, 0644)
	}
}

func (m *Manager) saveSessionsLocked() {
	if m.storePath == "" {
		return
	}
	// Per-session files: each session is one small atomic write instead of a
	// giant rewritable JSON blob — lazy-loadable, crash-safe, easy to delete.
	dir := filepath.Join(filepath.Dir(m.storePath), "sessions")
	_ = os.MkdirAll(dir, 0755)
	for _, s := range m.sessions {
		data, err := json.MarshalIndent(s, "", "  ")
		if err == nil {
			_ = os.WriteFile(filepath.Join(dir, s.ID+".json"), data, 0644)
		}
	}
	// The legacy single-file store is superseded by sessions/.
	_ = os.Remove(m.storePath)
}

// scheduleSave coalesces session JSON writes. A turn can issue many tool
// calls; each would otherwise rewrite the whole sessions file. The write is
// deferred ~500ms and always flushed by finishTurn/Stop, so nothing is lost.
// Safe to call from anywhere (uses its own mutex, not m.mu).
func (m *Manager) scheduleSave() {
	m.persistMu.Lock()
	m.persistDirty = true
	if m.persistTimer != nil {
		m.persistTimer.Stop()
	}
	m.persistTimer = time.AfterFunc(persistDebounce, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.persistMu.Lock()
		dirty := m.persistDirty
		m.persistDirty = false
		m.persistMu.Unlock()
		if dirty {
			m.saveSessionsLocked()
		}
	})
	m.persistMu.Unlock()
}
