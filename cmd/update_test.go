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

func TestUpdateCommandProxyFlagsAndOutput(t *testing.T) {
	origRun := runUpdate
	origVersion := buildVersion
	t.Cleanup(func() {
		runUpdate = origRun
		buildVersion = origVersion
	})

	buildVersion = "0.5.0"
	var gotOpts updater.Options
	runUpdate = func(_ context.Context, opts updater.Options) (updater.Result, error) {
		gotOpts = opts
		return updater.Result{
			CurrentVersion: "v0.5.0",
			TargetVersion:  "v0.5.0",
			UpToDate:       true,
			ProxyURL:       "http://127.0.0.1:7890",
			ProxySource:    updater.ProxySourceSystem,
		}, nil
	}

	// Conflicting flags must error before calling runUpdate.
	t.Setenv("TAVI_LANG", "en")
	var out bytes.Buffer
	if err := Execute(context.Background(), []string{"update", "--proxy", "http://127.0.0.1:7890", "--no-proxy"}, strings.NewReader(""), &out, &out); err == nil {
		t.Fatal("expected conflict error for --proxy and --no-proxy")
	}

	out.Reset()
	if err := Execute(context.Background(), []string{"update", "--check", "--proxy", "socks5://127.0.0.1:7891"}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatal(err)
	}
	if gotOpts.ProxyURL != "socks5://127.0.0.1:7891" || gotOpts.NoProxy {
		t.Fatalf("unexpected proxy opts: %+v", gotOpts)
	}
	if !strings.Contains(out.String(), "Proxy: http://127.0.0.1:7890 (system proxy)") {
		t.Fatalf("missing proxy line in English output:\n%s", out.String())
	}

	out.Reset()
	t.Setenv("TAVI_LANG", "zh-CN")
	if err := Execute(context.Background(), []string{"update", "--check", "--no-proxy"}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatal(err)
	}
	if !gotOpts.NoProxy || gotOpts.ProxyURL != "" {
		t.Fatalf("unexpected no-proxy opts: %+v", gotOpts)
	}
	if !strings.Contains(out.String(), "代理：http://127.0.0.1:7890（系统代理）") {
		t.Fatalf("missing proxy line in Chinese output:\n%s", out.String())
	}
}
