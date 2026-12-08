package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"tavi/internal/i18n"
	"tavi/internal/tools/maven"
)

func TestBilingualHelpIncludesTranslatedHeadingsAndFlags(t *testing.T) {
	for _, language := range []string{"en", "zh-CN"} {
		t.Run(language, func(t *testing.T) {
			t.Setenv("TAVI_LANG", language)
			for _, args := range [][]string{{"--help"}, {"help", "mcp", "request"}, {"mcp", "restart", "--help"}, {"toolchain", "init", "--help"}, {"open", "--help"}} {
				var out bytes.Buffer
				if err := Execute(context.Background(), args, strings.NewReader(""), &out, &out); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(out.String(), "tavi") {
					t.Fatal("missing executable name", &out)
				}
				if language == "zh-CN" {
					for _, forbidden := range []string{"Usage:", "Flags:", "Global 选项", "Available Commands:", "(default ", "help for "} {
						if strings.Contains(out.String(), forbidden) {
							t.Fatalf("untranslated %q: %s", forbidden, &out)
						}
					}
					if !strings.Contains(out.String(), "用法：") || !strings.Contains(out.String(), "选项：") {
						t.Fatal(out.String())
					}
				} else if !strings.Contains(out.String(), "Usage:") || !strings.Contains(out.String(), "Flags:") {
					t.Fatal(out.String())
				}
			}
		})
	}
}

func TestCommandsCaptureLocaleAtConstruction(t *testing.T) {
	t.Setenv("TAVI_LANG", "zh-CN")
	zh := NewRootCmd()
	t.Setenv("TAVI_LANG", "en")
	en := NewRootCmd()
	for _, test := range []struct {
		command *cobra.Command
		want    string
	}{{zh, "可用命令："}, {en, "Available Commands:"}} {
		var out bytes.Buffer
		test.command.SetOut(&out)
		test.command.SetArgs([]string{"--help"})
		if err := test.command.Execute(); err != nil || !strings.Contains(out.String(), test.want) {
			t.Fatal(out.String(), err)
		}
	}
}

func TestBilingualErrorsAndJSONDiagnostics(t *testing.T) {
	var machine []string
	for _, language := range []string{"en", "zh-CN"} {
		t.Setenv("TAVI_LANG", language)
		var out, diag bytes.Buffer
		err := Execute(context.Background(), []string{"mcp", "request", "server", "tools/call", "[]"}, strings.NewReader(""), &out, &diag)
		var coded interface{ ExitCode() int }
		if !errors.As(err, &coded) || coded.ExitCode() != 2 || !strings.Contains(err.Error(), "INVALID_JSON_ARGUMENTS") {
			t.Fatal(err)
		}
		want := "tool arguments must be a JSON object"
		if language == "zh-CN" {
			want = "工具参数必须为 JSON 对象"
		}
		if !strings.Contains(err.Error(), want) {
			t.Fatal(err)
		}
		err = Execute(context.Background(), []string{"mcp", "--json", "request", "server", "tools/call", "[]"}, strings.NewReader(""), &out, &diag)
		if err == nil || !json.Valid([]byte(err.Error())) {
			t.Fatal(err)
		}
		machine = append(machine, err.Error())
		err = Execute(context.Background(), []string{"open", "config", "idea", "--exe="}, strings.NewReader(""), &out, &diag)
		want = "--exe requires an executable path"
		if language == "zh-CN" {
			want = "--exe 需要指定可执行文件路径"
		}
		if err == nil || err.Error() != want {
			t.Fatal(err)
		}
	}
	if machine[0] != machine[1] {
		t.Fatal("language changed machine diagnostics", machine)
	}
}

func TestChineseParsingDiagnosticsPreserveInput(t *testing.T) {
	t.Setenv("TAVI_LANG", "zh-CN")
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"request timed out"}, "未知命令"},
		{[]string{"mcp", "--bad"}, "未知选项"},
		{[]string{"mcp", "request"}, "需要 2 至 3 个参数"},
		{[]string{"open"}, "需要 1 至 2 个参数"},
		{[]string{"toolchain", "init", "--bad"}, "未知选项"},
		{[]string{"help", "missing"}, "未知的帮助主题"},
	} {
		var out bytes.Buffer
		err := Execute(context.Background(), test.args, strings.NewReader(""), &out, &out)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("%v: %v", test.args, err)
		}
	}
}

func TestBilingualToolchainPromptAndMavenArgumentPassthrough(t *testing.T) {
	for _, language := range []string{"en", "zh-CN"} {
		t.Run(language, func(t *testing.T) {
			t.Setenv("TAVI_LANG", language)
			toolchainTestDeps(t)
			var out bytes.Buffer
			err := Execute(context.Background(), []string{"toolchain", "init"}, strings.NewReader("17\n3.9\n"), &out, &out)
			if err != nil {
				t.Fatal(err)
			}
			want := "JDK version: "
			if language == "zh-CN" {
				want = "JDK 版本："
			}
			if !strings.Contains(out.String(), want) {
				t.Fatal(out.String())
			}
			deps = baseTestDeps()
			args := []string{"--help", "-Dmessage=工具 request timed out", "--dry-run", "--", ""}
			var got []string
			deps.buildCommand = func(cfg maven.Config, args []string) (*exec.Cmd, error) {
				got = append([]string(nil), args...)
				return exec.Command(cfg.JavaCmd, args...), nil
			}
			err = Execute(context.Background(), append([]string{"mvn"}, args...), strings.NewReader(""), &out, &out)
			if err != nil || !reflect.DeepEqual(args, got) {
				t.Fatal(got, err)
			}
		})
	}
}

func TestCommandMetadataHasChineseTranslations(t *testing.T) {
	t.Setenv("TAVI_LANG", "en")
	zh := i18n.Translator{Language: i18n.Chinese}
	var walk func(*cobra.Command)
	walk = func(command *cobra.Command) {
		for _, text := range append([]string{command.Short}, strings.Split(command.Long, "\n\n")...) {
			if text != "" && zh.Text(text) == text {
				t.Errorf("%s: missing command translation for %q", command.CommandPath(), text)
			}
		}
		check := func(flag *pflag.Flag) {
			if flag.Name != "help" && zh.Text(flag.Usage) == flag.Usage {
				t.Errorf("%s --%s: missing flag translation", command.CommandPath(), flag.Name)
			}
		}
		command.LocalNonPersistentFlags().VisitAll(check)
		command.PersistentFlags().VisitAll(check)
		for _, child := range command.Commands() {
			walk(child)
		}
	}
	walk(NewRootCmd())
}
