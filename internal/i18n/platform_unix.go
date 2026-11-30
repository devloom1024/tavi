//go:build !windows

package i18n

// POSIX terminals provide locale through LC_ALL, LC_MESSAGES or LANG.
func systemLocale() string { return "" }
