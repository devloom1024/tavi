package cmd

import (
	"strings"
	"testing"

	"github.com/fatih/color"
)

func TestStyledHeader_UsesColorEscape(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "")
	original := color.NoColor
	color.NoColor = false
	defer func() { color.NoColor = original }()
	originalStyle := headerStyle
	headerStyle = color.New(color.FgCyan, color.Bold).SprintFunc()
	defer func() { headerStyle = originalStyle }()

	got := styledHeader("tavi")
	if !strings.Contains(got, "\x1b[") {
		t.Fatalf("expected ANSI color escape, got %q", got)
	}
}
