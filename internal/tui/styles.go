package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type themeStyles struct {
	header      lipgloss.Style
	tabActive   lipgloss.Style
	tabInactive lipgloss.Style
	card        lipgloss.Style
	cardFocused lipgloss.Style
	title       lipgloss.Style
	muted       lipgloss.Style
	ok          lipgloss.Style
	warn        lipgloss.Style
	danger      lipgloss.Style
	accent      lipgloss.Style
	badgeRule   lipgloss.Style
	badgeGlobal lipgloss.Style
	badgeDirect lipgloss.Style
	badgeRoot   lipgloss.Style
	modalBox    lipgloss.Style
	footer      lipgloss.Style
	toast       lipgloss.Style
	selectedRow lipgloss.Style
}

func defaultStyles() themeStyles {
	return themeStyles{
		header: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#111827", Dark: "#F9FAFB"}).
			Background(lipgloss.AdaptiveColor{Light: "#E5E7EB", Dark: "#1F2937"}).
			Padding(0, 1),
		tabActive: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(lipgloss.Color("#2563EB")).
			Padding(0, 1),
		tabInactive: lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "#374151", Dark: "#9CA3AF"}).
			Padding(0, 1),
		card: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.AdaptiveColor{Light: "#D1D5DB", Dark: "#374151"}).
			Padding(0, 1),
		cardFocused: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#3B82F6")).
			Padding(0, 1),
		title: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#1D4ED8", Dark: "#60A5FA"}),
		muted: lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "#6B7280", Dark: "#9CA3AF"}),
		ok: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#047857", Dark: "#34D399"}),
		warn: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"}),
		danger: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#F87171"}),
		accent: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#7C3AED", Dark: "#A78BFA"}),
		badgeRule: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(lipgloss.Color("#2563EB")).
			Padding(0, 1),
		badgeGlobal: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(lipgloss.Color("#D97706")).
			Padding(0, 1),
		badgeDirect: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(lipgloss.Color("#059669")).
			Padding(0, 1),
		badgeRoot: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(lipgloss.Color("#DC2626")).
			Padding(0, 0),
		modalBox: lipgloss.NewStyle().
			Border(lipgloss.DoubleBorder()).
			BorderForeground(lipgloss.Color("#F59E0B")).
			Padding(1, 2),
		footer: lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "#4B5563", Dark: "#9CA3AF"}).
			Background(lipgloss.AdaptiveColor{Light: "#F3F4F6", Dark: "#111827"}).
			Padding(0, 1),
		toast: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#111827")).
			Background(lipgloss.Color("#FDE68A")).
			Padding(0, 1),
		selectedRow: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(lipgloss.Color("#1D4ED8")),
	}
}

func clampLines(block string, maxWidth int) string {
	if maxWidth <= 0 {
		return block
	}
	lines := strings.Split(block, "\n")
	for i, line := range lines {
		if lipgloss.Width(line) > maxWidth {
			lines[i] = ansi.Truncate(line, maxWidth, "")
		}
	}
	return strings.Join(lines, "\n")
}

func formatBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	const (
		KB = 1024.0
		MB = KB * 1024
		GB = MB * 1024
		TB = GB * 1024
	)
	f := float64(n)
	switch {
	case f >= TB:
		return fmt.Sprintf("%.2f TB", f/TB)
	case f >= GB:
		return fmt.Sprintf("%.2f GB", f/GB)
	case f >= MB:
		return fmt.Sprintf("%.1f MB", f/MB)
	case f >= KB:
		return fmt.Sprintf("%.1f KB", f/KB)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatRate(bps int64) string {
	return formatBytes(bps) + "/s"
}

func renderSparkline(samples []int64, width int) string {
	if width <= 0 {
		return ""
	}
	blocks := []rune{'▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}
	if len(samples) == 0 {
		return strings.Repeat(string(blocks[0]), min(width, 20))
	}
	start := 0
	if len(samples) > width {
		start = len(samples) - width
	}
	view := samples[start:]
	var maxVal int64 = 1
	for _, v := range view {
		if v > maxVal {
			maxVal = v
		}
	}
	var b strings.Builder
	for _, v := range view {
		idx := int(v * int64(len(blocks)-1) / maxVal)
		if idx < 0 {
			idx = 0
		}
		if idx >= len(blocks) {
			idx = len(blocks) - 1
		}
		b.WriteRune(blocks[idx])
	}
	return b.String()
}

func modeLabel(mode string) string {
	switch mode {
	case "global":
		return "[全局]"
	case "direct":
		return "[直连]"
	default:
		return "[规则]"
	}
}

func nextMode(mode string) string {
	switch mode {
	case "rule":
		return "global"
	case "global":
		return "direct"
	default:
		return "rule"
	}
}
