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

// handleInputPaste processes pasted text, handling base64/data-URI images,
// dragged-and-dropped images/files, and collapsing long multi-line pastes
// into compact [Pasted text #N +M lines] tokens.
func (m *Model) handleInputPaste(raw string) {
	if m.decodeAndAttachBase64Image(raw) {
		m.syncLayout()
		return
	}
	if imgs, files := extractDroppedPaths(raw); len(imgs) > 0 || len(files) > 0 {
		for _, img := range imgs {
			m.addImageAttachment(img)
		}
		for _, f := range files {
			m.addImageAttachment(f)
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
	m.status = fmt.Sprintf("attached attachment_%d (%s)", len(m.attachedImages), filepath.Base(path))
}

func (m *Model) attachmentSaveDir() string {
	base := os.TempDir()
	if m.eng != nil && m.eng.Home() != "" {
		base = filepath.Join(m.eng.Home(), "attachments")
	}
	_ = os.MkdirAll(base, 0o755)
	return base
}

func (m *Model) nextAttachmentPath(ext string) string {
	if ext == "" {
		ext = ".png"
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	idx := len(m.attachedImages) + 1
	return filepath.Join(m.attachmentSaveDir(), fmt.Sprintf("attachment_%d_%d%s", idx, os.Getpid(), ext))
}

func (m *Model) decodeAndAttachBase64Image(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 64 {
		return false
	}
	var ext, b64 string
	if strings.HasPrefix(trimmed, "data:image/") {
		semi := strings.Index(trimmed, ";base64,")
		if semi <= len("data:image/") {
			return false
		}
		ext = strings.TrimPrefix(trimmed[:semi], "data:image/")
		if ext == "jpeg" {
			ext = "jpg"
		}
		b64 = trimmed[semi+len(";base64,"):]
	} else if strings.HasPrefix(trimmed, "iVBORw0KGgo") && !strings.ContainsAny(trimmed, " \t\n\r") {
		ext = "png"
		b64 = trimmed
	} else if strings.HasPrefix(trimmed, "/9j/") && !strings.ContainsAny(trimmed, " \t\n\r") {
		ext = "jpg"
		b64 = trimmed
	} else {
		return false
	}

	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(data) == 0 {
		return false
	}
	outPath := m.nextAttachmentPath(ext)
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		return false
	}
	m.addImageAttachment(outPath)
	return true
}

func (m *Model) pasteFromOSClipboard() {
	outPath := m.nextAttachmentPath(".png")
	if tryReadClipboardImage(outPath) {
		m.addImageAttachment(outPath)
		m.syncLayout()
		return
	}
	_ = os.Remove(outPath)
	if text, err := readClipboardText(); err == nil && text != "" {
		m.handleInputPaste(text)
		return
	}
	m.status = "clipboard empty (paste image, file path, or text)"
}

func tryReadClipboardImage(outPath string) bool {
	switch runtime.GOOS {
	case "darwin":
		if _, err := exec.LookPath("pngpaste"); err == nil {
			if exec.Command("pngpaste", outPath).Run() == nil {
				if info, err := os.Stat(outPath); err == nil && info.Size() > 0 {
					return true
				}
			}
		}
		script := fmt.Sprintf(`try
set d to the clipboard as «class PNGf»
set f to open for access POSIX file %q with write permission
write d to f
close access f
return "ok"
on error
return "err"
end try`, outPath)
		out, err := exec.Command("osascript", "-e", script).Output()
		if err == nil && strings.TrimSpace(string(out)) == "ok" {
			if info, err := os.Stat(outPath); err == nil && info.Size() > 0 {
				return true
			}
		}
	case "windows":
		ps := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms; $img = [System.Windows.Forms.Clipboard]::GetImage(); if ($img -ne $null) { $img.Save(%q, [System.Drawing.Imaging.ImageFormat]::Png); exit 0 } else { exit 1 }`, outPath)
		if exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps).Run() == nil {
			if info, err := os.Stat(outPath); err == nil && info.Size() > 0 {
				return true
			}
		}
	default:
		if _, err := exec.LookPath("wl-paste"); err == nil {
			if data, err := exec.Command("wl-paste", "--type", "image/png").Output(); err == nil && len(data) > 0 {
				if os.WriteFile(outPath, data, 0o600) == nil {
					return true
				}
			}
		}
		if _, err := exec.LookPath("xclip"); err == nil {
			if data, err := exec.Command("xclip", "-selection", "clipboard", "-t", "image/png", "-o").Output(); err == nil && len(data) > 0 {
				if os.WriteFile(outPath, data, 0o600) == nil {
					return true
				}
			}
		}
	}
	return false
}

func readClipboardText() (string, error) {
	var out []byte
	var err error
	switch runtime.GOOS {
	case "darwin":
		out, err = exec.Command("pbpaste").Output()
	case "windows":
		out, err = exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", "Get-Clipboard -Raw").Output()
	default:
		if _, lp := exec.LookPath("wl-paste"); lp == nil {
			out, err = exec.Command("wl-paste", "--no-newline").Output()
		} else if _, lp := exec.LookPath("xclip"); lp == nil {
			out, err = exec.Command("xclip", "-selection", "clipboard", "-o").Output()
		} else {
			out, err = exec.Command("xsel", "--clipboard", "--output").Output()
		}
	}
	return string(out), err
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
	for i, p := range m.attachedImages {
		icon := "📎"
		if isImageExt(filepath.Ext(p)) {
			icon = "🖼"
		}
		pills = append(pills, attachPillStyle.Render(fmt.Sprintf("%s attachment_%d", icon, i+1)))
	}
	pills = append(pills, statusStyle.Render("(ctrl+x clear)"))
	return strings.Join(pills, " ")
}

func blockPlainText(b block) string {
	if b.rendered != "" {
		return strings.TrimSpace(stripAnsi(b.rendered))
	}
	return strings.TrimSpace(b.content)
}

func (m Model) selectedOrLastText() (string, string) {
	if m.blockCursorActive && m.blockCursor >= 0 && m.blockCursor < len(m.transcript) {
		b := m.transcript[m.blockCursor]
		if txt := blockPlainText(b); txt != "" {
			return txt, "selected block"
		}
	}
	return m.lastAssistantText(), "last response"
}

func (m Model) lastAssistantText() string {
	for i := len(m.transcript) - 1; i >= 0; i-- {
		b := m.transcript[i]
		if b.kind == blockText && strings.TrimSpace(b.content) != "" {
			return blockPlainText(b)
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
