package ui

import (
	"fmt"
	"strings"

	"gioui.org/widget"
	"golang.org/x/exp/shiny/materialdesign/icons"
)

func mustIcon(data []byte) *widget.Icon {
	ic, err := widget.NewIcon(data)
	if err != nil {
		return nil
	}
	return ic
}

// Icons used across the pages.
var (
	iconChevron = mustIcon(icons.NavigationChevronRight)
	iconArrow   = mustIcon(icons.NavigationArrowForward)
	iconEdit    = mustIcon(icons.ContentCreate)
	iconDelete  = mustIcon(icons.ActionDelete)
	iconUp      = mustIcon(icons.NavigationArrowUpward)
	iconDown    = mustIcon(icons.NavigationArrowDownward)
	iconCheck   = mustIcon(icons.NavigationCheck)
	iconAdd     = mustIcon(icons.ContentAdd)
	// iconRefresh fronts the dashboard's address check: the question is always
	// the same, the answer is what is being fetched again.
	iconRefresh = mustIcon(icons.NavigationRefresh)
	// iconProbe fronts a proxy's reachability test.
	iconProbe = mustIcon(icons.NotificationNetworkCheck)
	// iconExport fronts writing the log out to a file.
	iconExport = mustIcon(icons.FileFileDownload)
	// iconEye shows a hidden password and iconEyeOff hides a shown one, so
	// each stands for what clicking it will do.
	iconEye    = mustIcon(icons.ActionVisibility)
	iconEyeOff = mustIcon(icons.ActionVisibilityOff)
)

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 3; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), [...]string{"KB", "MB", "GB", "TB"}[exp])
}

// truncate keeps long paths and targets from pushing a row out of shape.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return string(r[:n])
	}
	return string(r[:n-1]) + "…"
}

// summarise renders a rule's application or host list for the row subtitle.
func summarise(items []string, empty string) string {
	if len(items) == 0 {
		return empty
	}
	return truncate(strings.Join(items, ", "), 64)
}
