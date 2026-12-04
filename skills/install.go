package skills

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var nonSlugChars = regexp.MustCompile(`[^a-z0-9-]+`)

// InstallFromSource installs a skill from a URL (raw SKILL.md or GitHub
// repo/tree/blob URL), a local directory/file path, or raw SKILL.md markdown.
// scope may be "workspace" (default when activeWorkspace != "") or "global".
func (m *Manager) InstallFromSource(ctx context.Context, source, scope, activeWorkspace string) (*Skill, error) {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" {
		return nil, fmt.Errorf("skill source cannot be empty")
	}

	var content string
	var fallbackName string

	switch {
	case strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://"):
		rawURL, nameHint := resolveSkillURL(trimmed)
		fallbackName = nameHint
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, fmt.Errorf("invalid skill URL: %w", err)
		}
		client := &http.Client{Timeout: 15 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("fetch skill failed: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("fetch skill returned HTTP %d from %s", resp.StatusCode, rawURL)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return nil, fmt.Errorf("read skill response: %w", err)
		}
		content = string(b)

	case strings.HasPrefix(trimmed, "---"):
		content = trimmed
		fallbackName = "custom-skill"

	default:
		// Local file or directory path
		path := trimmed
		if strings.HasPrefix(path, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				path = filepath.Join(home, path[2:])
			}
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("skill path not found: %w", err)
		}
		if info.IsDir() {
			fallbackName = filepath.Base(path)
			skillMD := filepath.Join(path, "SKILL.md")
			b, err := os.ReadFile(skillMD)
			if err != nil {
				return nil, fmt.Errorf("directory %q does not contain SKILL.md: %w", path, err)
			}
			content = string(b)
		} else {
			base := filepath.Base(path)
			if strings.EqualFold(base, "SKILL.md") {
				fallbackName = filepath.Base(filepath.Dir(path))
			} else {
				fallbackName = strings.TrimSuffix(base, filepath.Ext(base))
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("read skill file: %w", err)
			}
			content = string(b)
		}
	}

	name, desc, body := parseSkillMarkdown(content, fallbackName)
	name = slugifySkillName(name)
	if name == "" {
		return nil, fmt.Errorf("could not determine valid kebab-case skill name")
	}

	return m.CreateSkill(CreateSkillRequest{
		Name:        name,
		Description: desc,
		Body:        body,
		Scope:       scope,
	}, activeWorkspace)
}

func resolveSkillURL(u string) (rawURL string, nameHint string) {
	u = strings.TrimRight(u, "/")
	// Convert GitHub tree/blob URLs to raw.githubusercontent.com
	// e.g. https://github.com/owner/repo/tree/main/skills/my-skill
	//      https://github.com/owner/repo/blob/main/skills/my-skill/SKILL.md
	if strings.HasPrefix(u, "https://github.com/") {
		rest := strings.TrimPrefix(u, "https://github.com/")
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 {
			owner, repo := parts[0], parts[1]
			if len(parts) >= 4 && (parts[2] == "tree" || parts[2] == "blob") {
				branch := parts[3]
				sub := strings.Join(parts[4:], "/")
				if sub == "" {
					return fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/SKILL.md", owner, repo, branch), repo
				}
				if !strings.HasSuffix(strings.ToLower(sub), ".md") {
					nameHint = parts[len(parts)-1]
					sub = sub + "/SKILL.md"
				} else if len(parts) >= 6 {
					nameHint = parts[len(parts)-2]
				} else {
					nameHint = repo
				}
				return fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/%s", owner, repo, branch, sub), nameHint
			}
			// Repo root
			return fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/main/SKILL.md", owner, repo), repo
		}
	}
	parts := strings.Split(u, "/")
	last := parts[len(parts)-1]
	if strings.HasSuffix(strings.ToLower(last), ".md") && len(parts) >= 2 {
		nameHint = parts[len(parts)-2]
	} else {
		nameHint = last
		if !strings.HasSuffix(strings.ToLower(u), ".md") {
			u = u + "/SKILL.md"
		}
	}
	return u, nameHint
}

func parseSkillMarkdown(content, fallbackName string) (name, desc, body string) {
	trimmed := strings.TrimSpace(content)
	name = fallbackName
	body = trimmed

	if strings.HasPrefix(trimmed, "---") {
		rest := trimmed[3:]
		if idx := strings.Index(rest, "\n---"); idx >= 0 {
			fm := rest[:idx]
			body = strings.TrimSpace(rest[idx+4:])
			for _, line := range strings.Split(fm, "\n") {
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				key := strings.ToLower(strings.TrimSpace(k))
				val := strings.Trim(strings.TrimSpace(v), `"'`)
				switch key {
				case "name":
					if val != "" {
						name = val
					}
				case "description":
					if val != "" {
						desc = val
					}
				}
			}
		}
	}
	if desc == "" {
		desc = "Installed skill: " + name
	}
	return name, desc, body
}

func slugifySkillName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.ReplaceAll(s, " ", "-")
	s = nonSlugChars.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	return s
}
