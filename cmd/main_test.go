package cmd

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// Host locale must not change existing assertions. Locale-specific tests
	// override TAVI_LANG per test and each command captures its own translator.
	os.Setenv("TAVI_LANG", "en")
	os.Exit(m.Run())
}
