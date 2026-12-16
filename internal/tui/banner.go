package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

// renderPixelMascot draws a crisp 12x8 monochrome half-block Pixel Cat
// (4 terminal rows high) with pointed ears, cutout eyes, titanium scarf,
// and curled tail adapted cleanly from activeTheme.Tokens.
func renderPixelMascot() string {
	grid := []string{
		"...PP..PP...",
		"...PPPPPP...",
		"..PP.PP.PP..",
		"..PPPPPPPP..",
		".SSSSSSSS...",
		"SS.PPPPPP.P.",
		"...PPPPPPP..",
		"...PP..PP...",
	}
	return renderHalfBlockSprite(grid, companionPalette())
}

// renderPerrinBlockLogo draws a crisp 3-line geometric block-letter PERRIN wordmark
// with a horizontal theme gradient.
func renderPerrinBlockLogo() string {
	lines := []string{
		"█▀█ █▀▀ █▀█ █▀█ █ █▄ █",
		"█▀▀ █▀▀ █▀▄ █▀▄ █ █ ▀█",
		"▀   ▀▀▀ ▀ ▀ ▀ ▀ ▀ ▀  ▀",
	}
	maxW := lipgloss.Width(lines[0])
	shades := lipgloss.Blend1D(max(2, maxW), activeTheme.Tokens.Primary, activeTheme.Tokens.Secondary)
	out := make([]string, len(lines))
	for r, line := range lines {
		var b strings.Builder
		colIdx := 0
		for _, ch := range line {
			c := shades[min(colIdx, len(shades)-1)]
			b.WriteString(lipgloss.NewStyle().Foreground(c).Bold(true).Render(string(ch)))
			colIdx++
		}
		out[r] = b.String()
	}
	return strings.Join(out, "\n")
}

func formatVersionLabel(version string) string {
	if version == "" || version == "dev" || strings.HasPrefix(version, "v") {
		return version
	}
	return "v" + version
}

// renderWelcome keeps the next action visible even on a short split pane.
func (m *Model) renderWelcome(width, height int) string {
	key, desc := "/sessions", "Resume a session"
	if !m.providerConfigured {
		key, desc = "/provider", "Connect a provider"
	}
	action := bannerKeyStyle.Render(key) + bannerDescStyle.Render("  "+desc)
	if height < 3 {
		return truncateToWidth(action, width)
	}
	title := gradientWordmark(width) + bannerDescStyle.Render("  "+formatVersionLabel(m.version))
	if width >= 40 && height >= 7 {
		title = lipgloss.JoinHorizontal(lipgloss.Center, renderPixelMascot(), "   ", renderPerrinBlockLogo())
	}
	rows := []string{truncateToWidth(title, width), "", truncateToWidth(action, width)}
	if height >= 9 && width >= 32 {
		rows = append(rows, bannerKeyStyle.Render("Ctrl+K   ")+bannerDescStyle.Render("  Command palette"))
	}
	return lipgloss.JoinVertical(lipgloss.Center, rows...)
}
