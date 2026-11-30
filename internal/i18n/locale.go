// Package i18n renders tavi-owned text. Translators are immutable and scoped
// to an invocation; protocol payloads and child process output are not translated.
package i18n

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const English = "en"
const Chinese = "zh-CN"

//go:embed locales/*.json
var localeFiles embed.FS

var catalogs = func() map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, lang := range []string{English, Chinese} {
		data, err := localeFiles.ReadFile("locales/" + lang + ".json")
		if err != nil {
			panic(err)
		}
		var messages map[string]string
		if err = json.Unmarshal(data, &messages); err != nil {
			panic(err)
		}
		out[lang] = messages
	}
	return out
}()

type Translator struct{ Language string }

func Detect() Translator { return Translator{Language: detect(os.LookupEnv, systemLocale)} }

func detect(lookup func(string) (string, bool), system func() string) string {
	for _, key := range []string{"TAVI_LANG", "LC_ALL", "LC_MESSAGES", "LANG"} {
		if value, ok := lookup(key); ok && strings.TrimSpace(value) != "" {
			return normalize(value)
		}
	}
	return normalize(system())
}

func normalize(value string) string {
	value = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(value), "_", "-"))
	value, _, _ = strings.Cut(value, ".")
	value, _, _ = strings.Cut(value, "@")
	if value == "zh" || strings.HasPrefix(value, "zh-") {
		return Chinese
	}
	return English
}

func (t Translator) Text(id string) string {
	if text, ok := catalogs[t.Language][id]; ok {
		return text
	}
	if text, ok := catalogs[English][id]; ok {
		return text
	}
	return id
}

func (t Translator) Sprintf(id string, args ...any) string { return fmt.Sprintf(t.Text(id), args...) }

type contextKey struct{}

func WithTranslator(ctx context.Context, t Translator) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, contextKey{}, t)
}
func FromContext(ctx context.Context) Translator {
	if ctx != nil {
		if t, ok := ctx.Value(contextKey{}).(Translator); ok {
			return t
		}
	}
	return Translator{Language: English}
}

// MessageError preserves the original error and formatting arguments until the
// CLI renders it. In particular paths, tool arguments and nested OS errors are
// data, never translated by substring replacement.
type MessageError struct {
	original error
	id       string
	args     []any
}

func Errorf(id string, args ...any) error {
	return &MessageError{original: fmt.Errorf(id, args...), id: id, args: args}
}
func (e *MessageError) Error() string { return e.original.Error() }
func (e *MessageError) Unwrap() error { return e.original }

type localizedError struct {
	original error
	text     string
}

func (e localizedError) Error() string { return e.text }
func (e localizedError) Unwrap() error { return e.original }
func (e localizedError) ExitCode() int {
	for err := e.original; err != nil; {
		if coded, ok := err.(interface{ ExitCode() int }); ok {
			return coded.ExitCode()
		}
		if wrapped, ok := err.(interface{ Unwrap() error }); ok {
			err = wrapped.Unwrap()
		} else {
			break
		}
	}
	return 1
}

func (t Translator) ErrorText(err error) string {
	if err == nil {
		return ""
	}
	if message, ok := err.(*MessageError); ok {
		args := append([]any(nil), message.args...)
		for i, arg := range args {
			if cause, ok := arg.(error); ok {
				args[i] = localizedError{original: cause, text: t.ErrorText(cause)}
			}
		}
		return fmt.Errorf(t.Text(message.id), args...).Error()
	}
	if local, ok := err.(interface{ Localized(Translator) string }); ok {
		return local.Localized(t)
	}
	return t.Diagnostic(err.Error())
}

func (t Translator) Error(err error) error {
	if err == nil {
		return nil
	}
	// JSON diagnostics and machine-readable results retain their original text.
	if _, ok := err.(interface{ PreserveLanguage() }); ok {
		return err
	}
	return localizedError{original: err, text: t.ErrorText(err)}
}
