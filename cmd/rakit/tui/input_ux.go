package tui

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"charm.land/lipgloss/v2"
)

var attachPillStyle = lipgloss.NewStyle().
	Foreground(colorTool).
	Background(colorKeyBg).
	Padding(0, 1)

func isImageExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp":
		return true
	}
	return false
}

// unescapeTerminalPath normalizes a dragged-and-dropped terminal path
// (removing surrounding quotes, file:// scheme, and backslash-escaped spaces).
func unescapeTerminalPath(tok string) string {
	tok = strings.TrimSpace(tok)
	if len(tok) >= 2 && ((tok[0] == '\'' && tok[len(tok)-1] == '\'') || (tok[0] == '"' && tok[len(tok)-1] == '"')) {
		tok = tok[1 : len(tok)-1]
	}
	if strings.HasPrefix(tok, "file://") {
		if u, err := url.Parse(tok); err == nil && u.Path != "" {
			tok = u.Path
		}
	}
	// Replace backslash-escaped characters common in macOS/zsh/bash drag-drop.
	var sb strings.Builder
	sb.Grow(len(tok))
	for i := 0; i < len(tok); i++ {
		if tok[i] == '\\' && i+1 < len(tok) {
			next := tok[i+1]
			if next == ' ' || next == '\\' || next == '\'' || next == '"' || next == '(' || next == ')' || next == '&' {
				sb.WriteByte(next)
				i++
				continue
			}
		}
		sb.WriteByte(tok[i])
	}
	return sb.String()
}

// splitShellTokens splits pasted drag-and-drop output into candidate paths,
// respecting quotes and backslash-escaped spaces.
func splitShellTokens(raw string) []string {
	var tokens []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false

	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}

	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if escaped {
			cur.WriteByte('\\')
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && !inSingle {
			escaped = true
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(c)
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(c)
			continue
		}
		if !inSingle && !inDouble && (c == '\n' || c == '\r' || c == ' ' || c == '\t') {
			flush()
			continue
		}
		cur.WriteByte(c)
	}
	if escaped {
		cur.WriteByte('\\')
	}
	flush()
	return tokens
}

// extractDroppedPaths inspects pasted text and returns verified local image and
// non-image file paths if every token in the paste resolves to an existing file.
func extractDroppedPaths(raw string) (images []string, files []string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	// Fast check: try whole string first (handles unescaped paths with spaces).
	whole := unescapeTerminalPath(trimmed)
	if strings.HasPrefix(whole, "/") || strings.HasPrefix(whole, "~/") {
		if strings.HasPrefix(whole, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				whole = filepath.Join(home, whole[2:])
			}
		}
		if info, err := os.Stat(whole); err == nil && !info.IsDir() {
			if isImageExt(filepath.Ext(whole)) {
				return []string{whole}, nil
			}
			return nil, []string{whole}
		}
	}

	tokens := splitShellTokens(trimmed)
	if len(tokens) == 0 {
		return nil, nil
	}
	for _, tok := range tokens {
		p := unescapeTerminalPath(tok)
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, p[2:])
			}
		}
		if !filepath.IsAbs(p) {
			return nil, nil
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return nil, nil
		}
		if isImageExt(filepath.Ext(p)) {
			images = append(images, p)
		} else {
			files = append(files, p)
		}
	}
	return images, files
}

// handleInputPaste processes pasted text, handling dragged-and-dropped images/files
// and collapsing long multi-line pastes into compact [Pasted text #N +M lines] tokens.
func (m *Model) handleInputPaste(raw string) {
	if imgs, files := extractDroppedPaths(raw); len(imgs) > 0 || len(files) > 0 {
		for _, img := range imgs {
			m.addImageAttachment(img)
		}
		if len(files) > 0 {
			var refs []string
			for _, f := range files {
				refs = append(refs, "@"+f)
			}
			m.textarea.InsertString(strings.Join(refs, " ") + " ")
		}
		m.syncLayout()
		return
	}

	lineCount := strings.Count(raw, "\n") + 1
	if lineCount >= 4 || len(raw) > 240 {
		if m.pastedChunks == nil {
			m.pastedChunks = make(map[string]string)
		}
		m.pastedSeq++
		var token string
		if lineCount >= 4 {
			token = fmt.Sprintf("[Pasted text #%d +%d lines]", m.pastedSeq, lineCount)
		} else {
			token = fmt.Sprintf("[Pasted text #%d +%d chars]", m.pastedSeq, len(raw))
		}
		m.pastedChunks[token] = raw
		m.textarea.InsertString(token)
		m.syncLayout()
		return
	}

	m.textarea.InsertString(raw)
	m.syncLayout()
}

func (m *Model) addImageAttachment(path string) {
	for _, existing := range m.attachedImages {
		if existing == path {
			return
		}
	}
	m.attachedImages = append(m.attachedImages, path)
	m.status = fmt.Sprintf("attached %s", filepath.Base(path))
}

func (m Model) expandPastedTokens(s string) string {
	if len(m.pastedChunks) == 0 {
		return s
	}
	out := s
	for tok, full := range m.pastedChunks {
		out = strings.ReplaceAll(out, tok, full)
	}
	return out
}

func (m Model) renderAttachmentBar() string {
	if len(m.attachedImages) == 0 {
		return ""
	}
	pills := make([]string, 0, len(m.attachedImages)+1)
	for _, img := range m.attachedImages {
		pills = append(pills, attachPillStyle.Render("🖼 "+filepath.Base(img)))
	}
	pills = append(pills, statusStyle.Render("(ctrl+x clear)"))
	return strings.Join(pills, " ")
}

func (m Model) lastAssistantText() string {
	for i := len(m.transcript) - 1; i >= 0; i-- {
		b := m.transcript[i]
		if b.kind == blockText && strings.TrimSpace(b.content) != "" {
			return b.content
		}
	}
	return ""
}

func copyToClipboard(text string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("nothing to copy")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbcopy")
	case "windows":
		if _, err := exec.LookPath("powershell"); err == nil {
			cmd = exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command",
				"[Console]::InputEncoding = [System.Text.Encoding]::UTF8; Set-Clipboard -Value ([Console]::In.ReadToEnd())")
		} else if _, err := exec.LookPath("clip"); err == nil {
			cmd = exec.Command("clip")
		}
	default:
		if _, err := exec.LookPath("wl-copy"); err == nil {
			cmd = exec.Command("wl-copy")
		} else if _, err := exec.LookPath("xclip"); err == nil {
			cmd = exec.Command("xclip", "-selection", "clipboard")
		} else if _, err := exec.LookPath("xsel"); err == nil {
			cmd = exec.Command("xsel", "--clipboard", "--input")
		}
	}
	if cmd != nil {
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	// Fallback to OSC 52 terminal clipboard escape sequence (works over SSH & Windows Terminal).
	enc := base64.StdEncoding.EncodeToString([]byte(text))
	if _, err := fmt.Fprintf(os.Stdout, "\x1b]52;c;%s\x07", enc); err != nil {
		return err
	}
	return nil
}
