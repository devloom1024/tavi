// Package configview renders the fields each tool exposes for read-only inspection.
package configview

import (
	"fmt"
	"io"

	"tavi/internal/config"
	"tavi/internal/i18n"
)

type field struct {
	label, value, source, status string
}

type Report struct {
	fields      []field
	diagnostics []error
}

func (r *Report) Add(label, value, source string) {
	r.fields = append(r.fields, field{label: label, value: value, source: source})
}

func (r *Report) Status(label, value, source, status string) {
	r.fields = append(r.fields, field{label: label, value: value, source: source, status: status})
}

func (r *Report) File(label, path, source string, legacy bool) {
	if path == "" {
		return
	}
	status := "selected"
	if exists, err := config.Exists(path); err != nil {
		status = "unreadable"
	} else if !exists {
		status = "missing"
	} else if legacy {
		status = "legacy fallback"
	}
	r.Status(label, path, source, status)
}

func (r *Report) Warn(err error) {
	if err != nil {
		r.diagnostics = append(r.diagnostics, err)
	}
}

func Write(out, diagnostics io.Writer, t i18n.Translator, name string, report Report) error {
	if _, err := fmt.Fprintln(out, name); err != nil {
		return err
	}
	for _, item := range report.fields {
		value := item.value
		if item.status != "" {
			status := t.Text(item.status)
			if value == "" {
				value = status
			} else {
				value += " [" + status + "]"
			}
		}
		if item.source != "" {
			value += " (" + t.Text(item.source) + ")"
		}
		if _, err := fmt.Fprintf(out, "  %s  %s\n", t.Text(item.label), value); err != nil {
			return err
		}
	}
	for _, err := range report.diagnostics {
		if _, err := fmt.Fprintf(diagnostics, "%s: %s\n", name, t.ErrorText(err)); err != nil {
			return err
		}
	}
	return nil
}
