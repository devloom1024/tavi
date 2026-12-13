package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"tavi/internal/updater"
)

func TestUpdateCommandCheckAndApply(t *testing.T) {
	origRun := runUpdate
	origVersion := buildVersion
	t.Cleanup(func() {
		runUpdate = origRun
		buildVersion = origVersion
	})

	buildVersion = "0.1.0"
	var gotOpts updater.Options
	runUpdate = func(_ context.Context, opts updater.Options) (updater.Result, error) {
		gotOpts = opts
		if opts.CheckOnly {
			return updater.Result{
				CurrentVersion:  "v0.1.0",
				TargetVersion:   "v0.2.0",
				UpdateAvailable: true,
			}, nil
		}
		return updater.Result{
			CurrentVersion: "v0.1.0",
			TargetVersion:  "v0.2.0",
			Updated:        true,
			ExecutablePath: "/usr/local/bin/tavi",
		}, nil
	}

	t.Setenv("TAVI_LANG", "en")
	var out bytes.Buffer
	if err := Execute(context.Background(), []string{"update", "--check"}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatal(err)
	}
	if !gotOpts.CheckOnly || gotOpts.CurrentVersion != "0.1.0" {
		t.Fatalf("unexpected options: %+v", gotOpts)
	}
	for _, want := range []string{"Current version: v0.1.0", "Latest version: v0.2.0", "Update available: v0.1.0 -> v0.2.0"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in output:\n%s", want, out.String())
		}
	}

	out.Reset()
	t.Setenv("TAVI_LANG", "zh-CN")
	if err := Execute(context.Background(), []string{"update", "--version", "v0.2.0", "--force"}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatal(err)
	}
	if gotOpts.CheckOnly || !gotOpts.Force || gotOpts.TargetVersion != "v0.2.0" {
		t.Fatalf("unexpected options: %+v", gotOpts)
	}
	if !strings.Contains(out.String(), "已更新 tavi：v0.1.0 -> v0.2.0") {
		t.Fatalf("unexpected localized output: %q", out.String())
	}
}
