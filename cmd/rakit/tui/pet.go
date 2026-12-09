package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
)

type petMood int

const (
	petMoodIdle petMood = iota
	petMoodThinking
	petMoodTool
	petMoodWriting
	petMoodHappy
	petMoodError
)

var (
	petCardStyle = lipgloss.NewStyle().
			Foreground(colorText)
	petArtIdleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorFocus)
	petArtThinkStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorAccent)
	petArtToolStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorWarn)
	petArtWriteStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorTool)
	petArtHappyStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorSuccess)
	petArtErrStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorDanger)
	petCaptionStyle = lipgloss.NewStyle().
			Foreground(colorMuted)
)

func (m Model) currentPetMood() petMood {
	if m.busy {
		if m.runningToolSummary() != "" {
			return petMoodTool
		}
		if m.cur.text >= 0 {
			return petMoodWriting
		}
		return petMoodThinking
	}
	if strings.Contains(strings.ToLower(m.status), "error") {
		return petMoodError
	}
	if !m.lastTurnAt.IsZero() && time.Since(m.lastTurnAt) < 4*time.Second {
		return petMoodHappy
	}
	return petMoodIdle
}

func (m Model) petSpeciesName() string {
	switch strings.ToLower(strings.TrimSpace(m.petSpecies)) {
	case "fox":
		return "fox"
	case "bot":
		return "bot"
	default:
		return "cat"
	}
}

func (m Model) petStyleForMood(mood petMood) lipgloss.Style {
	switch mood {
	case petMoodThinking:
		return petArtThinkStyle
	case petMoodTool:
		return petArtToolStyle
	case petMoodWriting:
		return petArtWriteStyle
	case petMoodHappy:
		return petArtHappyStyle
	case petMoodError:
		return petArtErrStyle
	default:
		return petArtIdleStyle
	}
}

func (m Model) petStatusCaption(mood petMood) string {
	switch mood {
	case petMoodThinking:
		dots := []string{"·  ", "·· ", "···"}[(m.tick/4)%3]
		return "pondering" + dots
	case petMoodTool:
		return "running tool!"
	case petMoodWriting:
		return "typing fast!"
	case petMoodHappy:
		return "job done! ✨"
	case petMoodError:
		return "ouch…"
	default:
		idleMsgs := []string{"chilling~", "ready to code", "watching files"}
		return idleMsgs[(m.tick/40)%len(idleMsgs)]
	}
}

// renderMiniPet returns a compact single-line animated pet for narrow layouts
// and the live activity bar.
func (m Model) renderMiniPet() string {
	if m.petHidden {
		return ""
	}
	mood := m.currentPetMood()
	species := m.petSpeciesName()
	f := (m.tick / 4) % 4

	var face string
	switch species {
	case "fox":
		switch mood {
		case petMoodThinking:
			face = []string{"/\\_/\\ (◔_◔)", "/\\_/\\ (◔.◔)", "/\\_/\\ (•_•)", "/\\_/\\ (◔_◔)"}[f]
		case petMoodTool:
			face = []string{"ฅ/\\_/\\ฅ⚡", "ฅ/\\_/\\ฅ*", "ฅ/\\_/\\ฅ⚡", "ฅ/\\_/\\ฅ~"}[f]
		case petMoodWriting:
			face = []string{"/\\_/\\✎", "/\\_/\\✏", "/\\_/\\✎", "/\\_/\\✨"}[f]
		case petMoodHappy:
			face = []string{"\\(•◡•)/✨", "\\(^◡^)/★", "\\(•◡•)/✨", "\\(^◡^)/"}[f]
		case petMoodError:
			face = "/\\_/\\ (×_×)"
		default:
			blink := (m.tick % 32) < 3
			if blink {
				face = "^•ω•^"
			} else {
				face = []string{"^•ﻌ•^", "^•ﻌ•^~", "^•ﻌ•^", "^•ﻌ•^~"}[f]
			}
		}
	case "bot":
		switch mood {
		case petMoodThinking:
			face = []string{"[◐_◐]✦", "[◓_◓]✦", "[◑_◑]✧", "[◒_◒]✧"}[f]
		case petMoodTool:
			face = []string{"[⚡_⚡]", "[⚙_⚙]", "[⚡_⚡]", "[⚙_⚙]"}[f]
		case petMoodWriting:
			face = []string{"[>◡<]✎", "[^◡^]✏", "[>◡<]✎", "[^◡^]✨"}[f]
		case petMoodHappy:
			face = []string{"\\[^◡^]/✨", "\\[*◡*]/★", "\\[^◡^]/✨", "\\[*◡*]/"}[f]
		case petMoodError:
			face = "[×_×]!"
		default:
			blink := (m.tick % 30) < 3
			if blink {
				face = "[-_-]"
			} else {
				face = []string{"[•_•]", "[•_•]~", "[•_•]", "[°_°]"}[f]
			}
		}
	default: // cat
		switch mood {
		case petMoodThinking:
			face = []string{"(=◉_◉=)✦", "(=◔_◔=)✧", "(=◉_◉=)✦", "(=•_•=) "} [f]
		case petMoodTool:
			face = []string{"ฅ(^•ﻌ•^)ฅ⚡", "ฅ(^•ﻌ•^)ฅ*", "ฅ(^•ﻌ•^)ฅ⚡", "ฅ(^•ﻌ•^)ฅ~"}[f]
		case petMoodWriting:
			face = []string{"(=≧◡≦=)✎", "(=^◡^=)✏", "(=≧◡≦=)✎", "(=^◡^=)✨"}[f]
		case petMoodHappy:
			face = []string{"\\(=^◡^=)/✨", "\\(=•◡•=)/★", "\\(=^◡^=)/✨", "\\(=•◡•=)/"}[f]
		case petMoodError:
			face = "(=×_×=)"
		default:
			blink := (m.tick % 32) < 3
			if blink {
				face = "(=─_─=)"
			} else {
				face = []string{"(=•_•=)", "(=•_•=)~", "(=•_•=)", "(=^_•=)"}[f]
			}
		}
	}
	return m.petStyleForMood(mood).Render(face)
}

// renderPetCard renders a 3-line animated pet companion block for the sidebar.
func (m Model) renderPetCard(innerW int) []string {
	if m.petHidden {
		return nil
	}
	mood := m.currentPetMood()
	species := m.petSpeciesName()
	f := (m.tick / 4) % 4

	var art [3]string
	switch species {
	case "fox":
		switch mood {
		case petMoodThinking:
			art = [3]string{
				"  /\\___/\\  " + []string{"✦", "✧", "·", "✧"}[f],
				" ( ◔   ◔ ) ",
				"  \\  ▽  /  ",
			}
		case petMoodTool:
			paws := []string{"⚡", "*", "⚡", "~"}[f]
			art = [3]string{
				"  /\\___/\\  " + paws,
				" ( ^   ^ ) ",
				"  ฅ─▽─▽─ฅ  ",
			}
		case petMoodWriting:
			art = [3]string{
				"  /\\___/\\  " + []string{"✎", "✏", "✎", "✨"}[f],
				" ( >   < ) ",
				"  \\  ▽  /~ ",
			}
		case petMoodHappy:
			art = [3]string{
				" \\/\\___/\\/ ✨",
				" ( ^   ^ ) ",
				"  \\  ◡  /  ",
			}
		case petMoodError:
			art = [3]string{
				"  /\\___/\\  !",
				" ( ×   × ) ",
				"  \\  ﹏ /  ",
			}
		default:
			eye := " •   • "
			if (m.tick % 32) < 3 {
				eye = " ─   ─ "
			}
			tail := []string{" ", "~", " ", "∿"}[f]
			art = [3]string{
				"  /\\___/\\  ",
				" (" + eye + ") ",
				"  \\  ▽  /" + tail + " ",
			}
		}
	case "bot":
		switch mood {
		case petMoodThinking:
			sp := []string{"◐", "◓", "◑", "◒"}[f]
			art = [3]string{
				"   ┌─┴─┐  " + sp,
				"   │◉ ◉│   ",
				"   └─┬─┘   ",
			}
		case petMoodTool:
			art = [3]string{
				"   ┌─⚡─┐   ",
				"  [│⚙ ⚙│]  ",
				"   └─┬─┘   ",
			}
		case petMoodWriting:
			art = [3]string{
				"   ┌─┴─┐  " + []string{"✎", "✏", "✎", "✨"}[f],
				"   │> <│   ",
				"   └─◡─┘   ",
			}
		case petMoodHappy:
			art = [3]string{
				"  \\┌─★─┐/ ✨",
				"   │^ ^│   ",
				"   └─◡─┘   ",
			}
		case petMoodError:
			art = [3]string{
				"   ┌─!─┐   ",
				"   │× ×│   ",
				"   └─﹏─┘   ",
			}
		default:
			eyes := "│• •│"
			if (m.tick % 30) < 3 {
				eyes = "│─ ─│"
			}
			ant := []string{"┴", "┼", "┴", "┬"}[f]
			art = [3]string{
				"   ┌─" + ant + "─┐   ",
				"   " + eyes + "   ",
				"   └─┬─┘   ",
			}
		}
	default: // cat
		switch mood {
		case petMoodThinking:
			sp := []string{"✦", "✧", "·", "✧"}[f]
			art = [3]string{
				"  /\\_/\\   " + sp,
				" ( ◉.◉ )   ",
				"  > ^ <    ",
			}
		case petMoodTool:
			paws := []string{"⚡", "*", "⚡", "~"}[f]
			art = [3]string{
				"  /\\_/\\   " + paws,
				" ( ^.^ )   ",
				" ฅ─^─^─ฅ   ",
			}
		case petMoodWriting:
			art = [3]string{
				"  /\\_/\\   " + []string{"✎", "✏", "✎", "✨"}[f],
				" ( ≧◡≦ )   ",
				"  > ^ < ~  ",
			}
		case petMoodHappy:
			art = [3]string{
				" \\/\\_/\\/  ✨",
				" ( ^◡^ )   ",
				"  > ◡ <    ",
			}
		case petMoodError:
			art = [3]string{
				"  /\\_/\\   !",
				" ( ×_× )   ",
				"  > ﹏ <   ",
			}
		default:
			eyes := " •.• "
			if (m.tick % 32) < 3 {
				eyes = " ─.─ "
			}
			tail := []string{" ", "~", " ", "∿"}[f]
			art = [3]string{
				"  /\\_/\\    ",
				" (" + eyes + ")   ",
				"  > ^ < " + tail + "  ",
			}
		}
	}

	style := m.petStyleForMood(mood)
	caption := fitSidebarText(m.petStatusCaption(mood), innerW)
	return []string{
		style.Render(art[0]),
		style.Render(art[1]) + " " + petCaptionStyle.Render(fitSidebarText(species, max(1, innerW-12))),
		style.Render(art[2]) + " " + petCaptionStyle.Render(caption),
	}
}

// renderProgressWave renders a compact animated wave bar while working.
func (m Model) renderProgressWave() string {
	const width = 6
	pos := (m.tick / 2) % (width * 2 - 2)
	if pos >= width {
		pos = (width * 2 - 2) - pos
	}
	var sb strings.Builder
	for i := 0; i < width; i++ {
		if i == pos {
			sb.WriteString("▰")
		} else {
			sb.WriteString("▱")
		}
	}
	return lipgloss.NewStyle().Foreground(colorAccent).Render(sb.String())
}

// animatedToolDot returns a spinning dot glyph for running tool blocks.
func (m Model) animatedToolDot() string {
	frames := []string{"◐", "◓", "◑", "◒"}
	return toolDotRunStyle.Render(frames[(m.tick/2)%len(frames)])
}

// formatPetBannerLine returns a compact pet greeting for the landing card.
func (m Model) formatPetBannerLine() string {
	if m.petHidden {
		return ""
	}
	return fmt.Sprintf("  %s  %s", m.renderMiniPet(), petCaptionStyle.Render("companion active (/pet to switch or hide)"))
}
