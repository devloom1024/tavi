package i18n

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestLocaleDetectionPrecedenceAndNormalization(t *testing.T) {
	for _, test := range []struct {
		name         string
		env          map[string]string
		system, want string
	}{
		{"explicit Chinese", map[string]string{"TAVI_LANG": "zh_CN.UTF-8", "LC_ALL": "en_US.UTF-8"}, "en-US", Chinese},
		{"explicit English", map[string]string{"TAVI_LANG": "en", "LANG": "zh_CN.UTF-8"}, "zh-CN", English},
		{"locale all", map[string]string{"LC_ALL": "en_US.UTF-8", "LC_MESSAGES": "zh_CN", "LANG": "zh_CN"}, "zh-CN", English},
		{"messages", map[string]string{"LC_MESSAGES": "zh_Hans_CN", "LANG": "en_US"}, "en-US", Chinese},
		{"lang", map[string]string{"LANG": "zh_TW.UTF-8"}, "en-US", Chinese},
		{"empty ignored", map[string]string{"TAVI_LANG": " ", "LC_ALL": "", "LANG": "zh-CN"}, "en-US", Chinese},
		{"system", nil, "zh-CN", Chinese},
		{"unsupported override", map[string]string{"TAVI_LANG": "fr_FR", "LANG": "zh-CN"}, "zh-CN", English},
		{"C locale", map[string]string{"LANG": "C.UTF-8"}, "zh-CN", English},
		{"no locale", nil, "", English},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := detect(func(key string) (string, bool) { v, ok := test.env[key]; return v, ok }, func() string { return test.system })
			if got != test.want {
				t.Fatalf("got %s; want %s", got, test.want)
			}
		})
	}
}

func TestCatalogKeysAndFormattingArgumentsStayInSync(t *testing.T) {
	specifiers := regexp.MustCompile(`%[-+# .0-9\[\]*]*[A-Za-z%]`)
	if len(catalogs[English]) != len(catalogs[Chinese]) {
		t.Fatal("catalog sizes differ")
	}
	for id, en := range catalogs[English] {
		zh, ok := catalogs[Chinese][id]
		if !ok || zh == "" || en == "" {
			t.Errorf("missing translation: %q", id)
			continue
		}
		if !slices.Equal(specifiers.FindAllString(en, -1), specifiers.FindAllString(zh, -1)) {
			t.Errorf("format arguments differ: %q\nen: %s\nzh: %s", id, en, zh)
		}
	}
	if got := (Translator{Language: "unsupported"}).Text("目录路径不能为空"); got != "directory path must not be empty" {
		t.Fatal("English fallback failed", got)
	}
}

func TestMessageErrorsPreserveUserDataAndErrorChain(t *testing.T) {
	cause := errors.New("request cancelled")
	path := `D:/request timed out/配置 %s.toml`
	err := Errorf("读取工具链配置 %q: %w", path, cause)
	localized := (Translator{Language: English}).Error(err)
	if !errors.Is(localized, cause) {
		t.Fatal("lost wrapped error")
	}
	if !strings.Contains(localized.Error(), fmt.Sprintf("%q", path)) {
		t.Fatal("path was changed", localized)
	}
	if !strings.HasPrefix(localized.Error(), "read toolchain configuration") {
		t.Fatal(localized)
	}
	typed := Errorf("configuration already exists: %s", "No matching workers")
	zh := (Translator{Language: Chinese}).Error(typed)
	if !strings.Contains(zh.Error(), "No matching workers") {
		t.Fatal("translated user argument", zh)
	}
}

type codedError struct{}

func (codedError) Error() string { return "request timed out" }
func (codedError) ExitCode() int { return 124 }

type preservedError struct{}

func (preservedError) Error() string     { return `{"message":"request cancelled"}` }
func (preservedError) PreserveLanguage() {}

func TestLocalizedErrorsRetainExitCodeAndMachineText(t *testing.T) {
	zh := Translator{Language: Chinese}
	err := zh.Error(codedError{})
	var code interface{ ExitCode() int }
	if !errors.As(err, &code) || code.ExitCode() != 124 || err.Error() != "请求超时" {
		t.Fatal(err)
	}
	if got := zh.Error(preservedError{}); got.Error() != (preservedError{}).Error() {
		t.Fatal(got)
	}
	if got := zh.Diagnostic(`unknown command "request timed out" for "tavi"`); !strings.Contains(got, "未知命令") || !strings.Contains(got, "request timed out") {
		t.Fatal(got)
	}
}

func TestTranslatorContextsDoNotShareMutableLanguage(t *testing.T) {
	var wg sync.WaitGroup
	for _, language := range []string{English, Chinese} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := WithTranslator(context.Background(), Translator{Language: language})
			for i := 0; i < 100; i++ {
				if FromContext(ctx).Language != language {
					t.Error("locale leaked between contexts")
				}
			}
		}()
	}
	wg.Wait()
}

func TestOwnedErrorFormatsHaveTranslations(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == ".gocache" || d.Name() == "bin" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Errorf" {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "i18n" {
				return true
			}
			literal, ok := call.Args[0].(*ast.BasicLit)
			if !ok {
				return true
			}
			id, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatal(err)
			}
			for _, language := range []string{English, Chinese} {
				if _, ok := catalogs[language][id]; !ok {
					t.Errorf("%s: missing %s translation for %q", path, language, id)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
