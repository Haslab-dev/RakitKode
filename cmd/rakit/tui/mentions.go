package tui

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const atMaxRows = 8

var atSkipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true,
	"build": true, ".next": true, ".cache": true, ".venv": true, "target": true,
	".idea": true, ".vscode": true, "bin": true, "obj": true, "coverage": true,
	"__pycache__": true, ".worktrees": true, ".rakitkode": true, ".rakit": true, ".forge": true,
}

func shouldSkipDir(name string) bool {
	if atSkipDirs[name] {
		return true
	}
	return strings.HasPrefix(name, ".") && name != "."
}

// buildFileIndex lists workspace-relative files for @-mention completion.
func buildFileIndex(root string) []string {
	if root == "" {
		return nil
	}
	var files []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if shouldSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil || strings.HasPrefix(rel, "..") {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		if len(files) >= 5000 {
			return filepath.SkipAll
		}
		return nil
	})
	sort.Slice(files, func(i, j int) bool {
		di, dj := strings.Count(files[i], "/"), strings.Count(files[j], "/")
		if di != dj {
			return di < dj
		}
		return files[i] < files[j]
	})
	return files
}

// buildDirIndex lists workspace-relative folders (with trailing "/") for @-mention completion.
func buildDirIndex(root string) []string {
	if root == "" {
		return nil
	}
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if path != root && shouldSkipDir(d.Name()) {
			return filepath.SkipDir
		}
		if path != root {
			rel, rerr := filepath.Rel(root, path)
			if rerr == nil && !strings.HasPrefix(rel, "..") {
				dirs = append(dirs, filepath.ToSlash(rel)+"/")
				if len(dirs) >= 1500 {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	sort.Slice(dirs, func(i, j int) bool {
		di, dj := strings.Count(dirs[i], "/"), strings.Count(dirs[j], "/")
		if di != dj {
			return di < dj
		}
		return dirs[i] < dirs[j]
	})
	return dirs
}

// updateAtMenu opens/closes the @-mention popup based on the current draft.
func (m *Model) updateAtMenu() {
	if m.eng == nil {
		m.atOpen = false
		return
	}
	value := m.textarea.Value()
	idx := strings.LastIndex(value, "@")
	if idx < 0 {
		m.atOpen = false
		return
	}
	if idx > 0 {
		switch value[idx-1] {
		case ' ', '\t', '\n', '(', '"', '\'':
		default:
			m.atOpen = false
			return
		}
	}
	query := value[idx+1:]
	if strings.ContainsAny(query, " \t\n") {
		m.atOpen = false
		return
	}
	items := m.fileCandidates(query)
	if len(items) == 0 {
		m.atOpen = false
		return
	}
	if !m.atOpen || m.atStart != idx {
		m.atSelected = 0
	}
	m.atOpen = true
	m.atStart = idx
	m.atItems = items
	if m.atSelected >= len(items) {
		m.atSelected = 0
	}
}

func (m *Model) fileCandidates(query string) []string {
	if m.fileIndex == nil {
		m.fileIndex = buildFileIndex(m.eng.Workspace())
	}
	if m.dirIndex == nil {
		m.dirIndex = buildDirIndex(m.eng.Workspace())
	}
	all := make([]string, 0, len(m.dirIndex)+len(m.fileIndex))
	all = append(all, m.dirIndex...)
	all = append(all, m.fileIndex...)

	if query == "" {
		if len(all) > atMaxRows {
			return all[:atMaxRows]
		}
		return all
	}
	ql := strings.ToLower(filepath.ToSlash(query))
	var prefix, contains []string
	for _, f := range all {
		lf := strings.ToLower(f)
		base := strings.ToLower(filepath.Base(strings.TrimSuffix(f, "/")))
		if strings.HasPrefix(lf, ql) || strings.HasPrefix(base, ql) {
			prefix = append(prefix, f)
			if len(prefix) >= atMaxRows {
				break
			}
			continue
		}
		if strings.Contains(lf, ql) && len(contains) < atMaxRows {
			contains = append(contains, f)
		}
	}
	if len(prefix) < atMaxRows {
		for _, c := range contains {
			prefix = append(prefix, c)
			if len(prefix) >= atMaxRows {
				break
			}
		}
	}
	return prefix
}

// completeAtMention inserts the selected file or folder path.
func (m *Model) completeAtMention() {
	if !m.atOpen || m.atSelected < 0 || m.atSelected >= len(m.atItems) {
		m.atOpen = false
		return
	}
	value := m.textarea.Value()
	if m.atStart < 0 || m.atStart > len(value) {
		m.atOpen = false
		return
	}
	chosen := m.atItems[m.atSelected]
	if strings.HasSuffix(chosen, "/") {
		m.textarea.SetValue(value[:m.atStart] + "@" + chosen)
		m.updateAtMenu()
		return
	}
	m.textarea.SetValue(value[:m.atStart] + "@" + chosen + " ")
	m.atOpen = false
	m.atItems = nil
}

// renderAtMenu renders the @-mention candidate popup.
func (m Model) renderAtMenu() string {
	if !m.atOpen || len(m.atItems) == 0 {
		return ""
	}
	start := 0
	if m.atSelected >= atMaxRows {
		start = m.atSelected - atMaxRows + 1
	}
	end := start + atMaxRows
	if end > len(m.atItems) {
		end = len(m.atItems)
	}
	var rows []string
	for i := start; i < end; i++ {
		cursor, style := "  ", menuRowStyle
		if i == m.atSelected {
			cursor, style = "❯ ", menuRowSelectedStyle
		}
		rows = append(rows, style.Render(cursor+truncate(m.atItems[i], 64)))
	}
	hint := fmt.Sprintf("  ↑/↓ navigate · enter/tab insert · esc close  %d/%d", m.atSelected+1, len(m.atItems))
	rows = append(rows, statusStyle.Render(hint))
	return menuStyle.Render(strings.Join(rows, "\n"))
}

// mentionsInDraft resolves @tokens in the submitted value to existing files.
func (m *Model) mentionsInDraft(value string) []string {
	if m.eng == nil {
		return nil
	}
	root := m.eng.Workspace()
	var out []string
	seen := map[string]bool{}
	for _, field := range strings.Fields(value) {
		if !strings.HasPrefix(field, "@") {
			continue
		}
		p := strings.Trim(field[1:], ".,;:!?)]}\"'")
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		if info.IsDir() {
			if entries, err := os.ReadDir(p); err == nil {
				added := 0
				for _, e := range entries {
					if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
						continue
					}
					fp := filepath.Join(p, e.Name())
					if !seen[fp] {
						seen[fp] = true
						out = append(out, fp)
						added++
						if added >= 8 {
							break
						}
					}
				}
			}
			continue
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}
