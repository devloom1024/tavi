package javarun

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWindowsCommandLineLengthAndEscaping(t *testing.T) {
	if got := escapeWindowsArg(""); got != `""` {
		t.Fatalf("empty arg = %q", got)
	}
	if got := escapeWindowsArg(`C:\Program Files\Java\bin\java.exe`); got != `"C:\Program Files\Java\bin\java.exe"` {
		t.Fatalf("quoted path = %q", got)
	}
	if got := escapeWindowsArg(`C:\dir with space\`); got != `"C:\dir with space\\"` {
		t.Fatalf("trailing slash = %q", got)
	}
	if got := escapeWindowsArg(`say "hi"`); got != `"say \"hi\""` {
		t.Fatalf("inner quotes = %q", got)
	}

	// Surrogate pair rune (U+1F600) counts as 2 UTF-16 code units.
	if got := utf16Len("a😀b"); got != 4 {
		t.Fatalf("utf16Len = %d, want 4", got)
	}
	if got := windowsCommandLineLength("java", []string{"-cp", "a;b", "Main"}); got != len("java -cp a;b Main")+1 {
		t.Fatalf("windowsCommandLineLength = %d", got)
	}
}

func TestFormatArgfileEscaping(t *testing.T) {
	got := formatArgfile([]string{
		"-cp",
		`C:\Users\new\test.jar;C:\Program Files\app\classes`,
		`say "hello"`,
		"#not-a-comment",
		"line1\nline2\tend",
		"",
	})
	want := strings.Join([]string{
		`"-cp"`,
		`"C:\\Users\\new\\test.jar;C:\\Program Files\\app\\classes"`,
		`"say \"hello\""`,
		`"#not-a-comment"`,
		`"line1\nline2\tend"`,
		`""`,
	}, "\n") + "\n"
	if got != want {
		t.Fatalf("formatArgfile mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestBuildClasspathManifestFormatting(t *testing.T) {
	env := launchEnvironment{
		goos: "windows",
		isDir: func(path string) bool {
			return strings.HasSuffix(path, "classes")
		},
		absPath: func(path string) (string, error) { return path, nil },
	}
	entries := []string{
		`C:\Users\张三\my app [v1]\target\classes`,
		`D:\repo\org\example\lib #1 (beta).jar`,
		`\\fileserver\shared libs\extra%20.jar`,
	}
	manifestBytes, err := buildClasspathManifest(entries, env)
	if err != nil {
		t.Fatal(err)
	}
	manifest := string(manifestBytes)

	// Verify JAR manifest line-length spec: every line (excluding CRLF) <= 72 bytes.
	lines := strings.Split(manifest, "\r\n")
	for i, line := range lines {
		if len(line) > 72 {
			t.Fatalf("manifest line %d exceeds 72 bytes (%d): %q", i, len(line), line)
		}
	}

	// Unfold continuation lines ("\r\n ") to inspect full Class-Path value.
	unfolded := strings.ReplaceAll(manifest, "\r\n ", "")
	for _, want := range []string{
		"Manifest-Version: 1.0\r\n",
		"file:///C:/Users/%E5%BC%A0%E4%B8%89/my%20app%20%5Bv1%5D/target/classes/",
		"file:///D:/repo/org/example/lib%20%231%20(beta).jar",
		"file://fileserver/shared%20libs/extra%2520.jar",
	} {
		if !strings.Contains(unfolded, want) {
			t.Fatalf("manifest missing %q\nfull unfolded:\n%s", want, unfolded)
		}
	}
	if hasNonASCII(manifest) {
		t.Fatalf("manifest must be pure ASCII after percent-encoding:\n%s", manifest)
	}
}

func TestPrepareLaunchAutoStrategyMatrix(t *testing.T) {
	longASCII := make([]string, 0, 12)
	for i := 0; i < 12; i++ {
		longASCII = append(longASCII, `C:\Users\alice\.m2\repository\org\example\very-long-artifact-name-1.0.0.jar`)
	}
	longChinese := append([]string{`C:\Users\张三\project\target\classes`}, longASCII...)

	newEnv := func(goos string, major int, limit int) launchEnvironment {
		sep := ":"
		if goos == "windows" {
			sep = ";"
		}
		return launchEnvironment{
			goos:            goos,
			pathListSep:     sep,
			windowsLimit:    limit,
			unixLimit:       limit,
			unixSingleLimit: limit,
			detectMajor:     func(context.Context, string, string, string) int { return major },
			isDir:           func(path string) bool { return strings.HasSuffix(path, "classes") },
			absPath:         func(path string) (string, error) { return path, nil },
		}
	}

	t.Run("under threshold uses none", func(t *testing.T) {
		prepared, err := prepareLaunchWith(t.Context(), LaunchSpec{
			JavaCmd:   `C:\jdk\bin\java.exe`,
			Classpath: []string{`C:\app\target\classes`},
			Entry:     "demo.Main",
		}, newEnv("windows", 17, 24_000))
		if err != nil {
			t.Fatal(err)
		}
		defer prepared.Cleanup()
		if prepared.Strategy != ShortenNone {
			t.Fatalf("strategy = %s, want none", prepared.Strategy)
		}
	})

	t.Run("windows JDK 17 ASCII uses argfile", func(t *testing.T) {
		prepared, err := prepareLaunchWith(t.Context(), LaunchSpec{
			JavaCmd:     `C:\jdk\bin\java.exe`,
			JVMArgs:     []string{"-Xmx512m"},
			Classpath:   longASCII,
			Entry:       "demo.Main",
			ProgramArgs: []string{"--port", "8080"},
		}, newEnv("windows", 17, 200))
		if err != nil {
			t.Fatal(err)
		}
		if prepared.Strategy != ShortenArgfile {
			prepared.Cleanup()
			t.Fatalf("strategy = %s, want argfile", prepared.Strategy)
		}
		if len(prepared.Args) != 5 || prepared.Args[0] != "-Xmx512m" || !strings.HasPrefix(prepared.Args[1], "@") || prepared.Args[2] != "demo.Main" {
			prepared.Cleanup()
			t.Fatalf("unexpected args: %v", prepared.Args)
		}
		argfile := strings.TrimPrefix(prepared.Args[1], "@")
		data, err := os.ReadFile(argfile)
		if err != nil {
			prepared.Cleanup()
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `"-cp"`) || !strings.Contains(string(data), `C:\\Users\\alice`) {
			prepared.Cleanup()
			t.Fatalf("unexpected argfile content:\n%s", string(data))
		}
		prepared.Cleanup()
		if _, err := os.Stat(argfile); !os.IsNotExist(err) {
			t.Fatalf("expected argfile to be removed on cleanup")
		}
	})

	t.Run("windows JDK 21 non-ASCII falls back to manifest", func(t *testing.T) {
		prepared, err := prepareLaunchWith(t.Context(), LaunchSpec{
			JavaCmd:   `C:\jdk\bin\java.exe`,
			Classpath: longChinese,
			Entry:     "demo.Main",
		}, newEnv("windows", 21, 200))
		if err != nil {
			t.Fatal(err)
		}
		if prepared.Strategy != ShortenManifest {
			prepared.Cleanup()
			t.Fatalf("strategy = %s, want manifest", prepared.Strategy)
		}
		if len(prepared.Args) != 3 || prepared.Args[0] != "-cp" || prepared.Args[2] != "demo.Main" {
			prepared.Cleanup()
			t.Fatalf("unexpected args: %v", prepared.Args)
		}
		jarPath := prepared.Args[1]
		manifest := readManifestFromJar(t, jarPath)
		if !strings.Contains(strings.ReplaceAll(manifest, "\r\n ", ""), "file:///C:/Users/%E5%BC%A0%E4%B8%89/project/target/classes/") {
			prepared.Cleanup()
			t.Fatalf("unexpected manifest:\n%s", manifest)
		}
		prepared.Cleanup()
		if _, err := os.Stat(jarPath); !os.IsNotExist(err) {
			t.Fatalf("expected manifest jar to be removed on cleanup")
		}
	})

	t.Run("windows JDK 8 uses manifest", func(t *testing.T) {
		prepared, err := prepareLaunchWith(t.Context(), LaunchSpec{
			JavaCmd:   `C:\jdk8\bin\java.exe`,
			Classpath: longASCII,
			Entry:     "demo.Main",
		}, newEnv("windows", 8, 200))
		if err != nil {
			t.Fatal(err)
		}
		defer prepared.Cleanup()
		if prepared.Strategy != ShortenManifest {
			t.Fatalf("strategy = %s, want manifest", prepared.Strategy)
		}
	})

	t.Run("unknown JDK conservatively uses manifest", func(t *testing.T) {
		prepared, err := prepareLaunchWith(t.Context(), LaunchSpec{
			JavaCmd:   `C:\jdk\bin\java.exe`,
			Classpath: longASCII,
			Entry:     "demo.Main",
		}, newEnv("windows", 0, 200))
		if err != nil {
			t.Fatal(err)
		}
		defer prepared.Cleanup()
		if prepared.Strategy != ShortenManifest {
			t.Fatalf("strategy = %s, want manifest", prepared.Strategy)
		}
	})

	t.Run("linux over limit uses argfile even with unicode paths", func(t *testing.T) {
		prepared, err := prepareLaunchWith(t.Context(), LaunchSpec{
			JavaCmd:   "/usr/bin/java",
			Classpath: []string{"/home/张三/app/target/classes", "/home/张三/.m2/a.jar"},
			Entry:     "demo.Main",
		}, newEnv("linux", 17, 50))
		if err != nil {
			t.Fatal(err)
		}
		defer prepared.Cleanup()
		if prepared.Strategy != ShortenArgfile {
			t.Fatalf("strategy = %s, want argfile", prepared.Strategy)
		}
	})

	t.Run("huge JVM args expand argfile to hold all args", func(t *testing.T) {
		hugeJVM := []string{"-Dfoo=" + strings.Repeat("x", 300)}
		prepared, err := prepareLaunchWith(t.Context(), LaunchSpec{
			JavaCmd:     `C:\jdk\bin\java.exe`,
			JVMArgs:     hugeJVM,
			Classpath:   longASCII,
			Entry:       "demo.Main",
			ProgramArgs: []string{"arg1"},
		}, newEnv("windows", 17, 200))
		if err != nil {
			t.Fatal(err)
		}
		defer prepared.Cleanup()
		if prepared.Strategy != ShortenArgfile || len(prepared.Args) != 3 || !strings.HasPrefix(prepared.Args[0], "@") {
			t.Fatalf("expected JVM args moved into argfile, got %v", prepared.Args)
		}
	})

	t.Run("manifest without classpath errors", func(t *testing.T) {
		if _, err := prepareLaunchWith(t.Context(), LaunchSpec{
			JavaCmd: "/usr/bin/java",
			Entry:   "Hello.java",
			Shorten: ShortenManifest,
		}, newEnv("linux", 17, 200)); err == nil {
			t.Fatal("expected error for manifest mode without classpath")
		}
	})
}

func TestDetectJavaMajorFromHintAndReleaseFile(t *testing.T) {
	for raw, want := range map[string]int{
		"8":           8,
		"1.8":         8,
		"1.8.0_412":   8,
		"9":           9,
		"11.0.24":     11,
		"17.0.10-ea":  17,
		"21.0.5+11":   21,
		"25-internal": 25,
		"":            0,
		"invalid":     0,
	} {
		if got := parseJavaMajor(raw); got != want {
			t.Errorf("parseJavaMajor(%q) = %d, want %d", raw, got, want)
		}
	}

	jdkHome := t.TempDir()
	release := filepath.Join(jdkHome, "release")
	if err := os.WriteFile(release, []byte("IMPLEMENTOR=\"Eclipse Adoptium\"\nJAVA_VERSION=\"17.0.12\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := detectJavaMajor(t.Context(), "", jdkHome, ""); got != 17 {
		t.Fatalf("detectJavaMajor from release = %d, want 17", got)
	}
	if got := detectJavaMajor(t.Context(), "", jdkHome, "1.8"); got != 8 {
		t.Fatalf("detectJavaMajor from versionHint = %d, want 8", got)
	}
	if got := parseJavaVersionOutput("openjdk version \"21.0.3\" 2024-04-16\nOpenJDK Runtime Environment"); got != 21 {
		t.Fatalf("parseJavaVersionOutput = %d, want 21", got)
	}
}

func TestPrepareLaunchRealJVMExecution(t *testing.T) {
	javaBin, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java is unavailable")
	}
	javacBin, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("javac is unavailable")
	}
	major := detectJavaMajor(t.Context(), javaBin, "", "")
	if major < 9 {
		t.Skip("JDK 9+ is required to test both @argfile and manifest strategies")
	}

	root := t.TempDir()
	dirClasses := filepath.Join(root, "目录 with space [v1]", "classes")
	jarSrcDir := filepath.Join(root, "jar-src")
	jarClasses := filepath.Join(root, "jar-classes")
	mainSrcDir := filepath.Join(root, "main-src")
	for _, d := range []string{dirClasses, jarSrcDir, jarClasses, mainSrcDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	// Class 1 lives in a jar with spaces/unicode in its path.
	jarJava := filepath.Join(jarSrcDir, "JarHelper.java")
	if err := os.WriteFile(jarJava, []byte(`package demo; public class JarHelper { public static String value() { return "from-jar"; } }`), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), javacBin, "-d", jarClasses, jarJava).CombinedOutput(); err != nil {
		t.Fatalf("javac JarHelper failed: %v\n%s", err, string(out))
	}
	libJar := filepath.Join(root, "lib 目录 #1.jar")
	createJarFromDir(t, libJar, jarClasses)

	// Class 2 (Main) lives in a classes directory with spaces, brackets, and unicode.
	// Compile into an ASCII staging dir first because Windows javac.exe uses the active ANSI
	// code page for its own CLI arguments, then move the compiled classes into the unicode dir.
	mainJava := filepath.Join(mainSrcDir, "Main.java")
	mainSrc := `package demo;
public class Main {
	public static void main(String[] args) {
		System.out.println(JarHelper.value() + "|" + String.join(",", args));
	}
}`
	if err := os.WriteFile(mainJava, []byte(mainSrc), 0600); err != nil {
		t.Fatal(err)
	}
	asciiClasses := filepath.Join(root, "dir with space [v1]", "classes")
	asciiJar := filepath.Join(root, "lib #1.jar")
	if err := os.MkdirAll(asciiClasses, 0755); err != nil {
		t.Fatal(err)
	}
	createJarFromDir(t, asciiJar, jarClasses)
	if out, err := exec.CommandContext(t.Context(), javacBin, "-cp", asciiJar, "-d", asciiClasses, mainJava).CombinedOutput(); err != nil {
		t.Fatalf("javac Main failed: %v\n%s", err, string(out))
	}
	copyDirContents(t, asciiClasses, dirClasses)

	progArgs := []string{`C:\Users\new\test`, `hello "world"`}
	wantLine := `from-jar|C:\Users\new\test,hello "world"`

	// Manifest (Pathing JAR) must handle unicode, spaces, brackets, and '#' on every OS (including Windows).
	t.Run("manifest_unicode_and_special_chars", func(t *testing.T) {
		prepared, err := PrepareLaunch(t.Context(), LaunchSpec{
			JavaCmd:     javaBin,
			WorkDir:     root,
			JVMArgs:     []string{"-Xmx64m"},
			Classpath:   []string{dirClasses, libJar},
			Entry:       "demo.Main",
			ProgramArgs: progArgs,
			Shorten:     ShortenManifest,
		})
		if err != nil {
			t.Fatal(err)
		}
		out, err := exec.CommandContext(t.Context(), javaBin, prepared.Args...).CombinedOutput()
		prepared.Cleanup()
		if err != nil {
			t.Fatalf("java (manifest) failed: %v\nargs=%v\nout=%s", err, prepared.Args, string(out))
		}
		if strings.TrimSpace(string(out)) != wantLine {
			t.Fatalf("java (manifest) output = %q, want %q", strings.TrimSpace(string(out)), wantLine)
		}
	})

	// @argfile with ASCII paths containing spaces/brackets works across all platforms (including Windows ANSI code pages).
	t.Run("argfile_ascii_special_chars", func(t *testing.T) {
		prepared, err := PrepareLaunch(t.Context(), LaunchSpec{
			JavaCmd:     javaBin,
			WorkDir:     root,
			JVMArgs:     []string{"-Xmx64m"},
			Classpath:   []string{asciiClasses, asciiJar},
			Entry:       "demo.Main",
			ProgramArgs: progArgs,
			Shorten:     ShortenArgfile,
		})
		if err != nil {
			t.Fatal(err)
		}
		out, err := exec.CommandContext(t.Context(), javaBin, prepared.Args...).CombinedOutput()
		prepared.Cleanup()
		if err != nil {
			t.Fatalf("java (argfile) failed: %v\nargs=%v\nout=%s", err, prepared.Args, string(out))
		}
		if strings.TrimSpace(string(out)) != wantLine {
			t.Fatalf("java (argfile) output = %q, want %q", strings.TrimSpace(string(out)), wantLine)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("argfile_unicode_unix", func(t *testing.T) {
			prepared, err := PrepareLaunch(t.Context(), LaunchSpec{
				JavaCmd:     javaBin,
				WorkDir:     root,
				JVMArgs:     []string{"-Xmx64m"},
				Classpath:   []string{dirClasses, libJar},
				Entry:       "demo.Main",
				ProgramArgs: progArgs,
				Shorten:     ShortenArgfile,
			})
			if err != nil {
				t.Fatal(err)
			}
			out, err := exec.CommandContext(t.Context(), javaBin, prepared.Args...).CombinedOutput()
			prepared.Cleanup()
			if err != nil {
				t.Fatalf("java (argfile unix unicode) failed: %v\nargs=%v\nout=%s", err, prepared.Args, string(out))
			}
			if strings.TrimSpace(string(out)) != wantLine {
				t.Fatalf("java (argfile unix unicode) output = %q, want %q", strings.TrimSpace(string(out)), wantLine)
			}
		})
	}
}

func readManifestFromJar(t *testing.T, jarPath string) string {
	t.Helper()
	r, err := zip.OpenReader(jarPath)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, f := range r.File {
		if f.Name == "META-INF/MANIFEST.MF" {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer rc.Close()
			data, err := io.ReadAll(rc)
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
	}
	t.Fatalf("META-INF/MANIFEST.MF not found in %s", jarPath)
	return ""
}

func createJarFromDir(t *testing.T, jarPath, rootDir string) {
	t.Helper()
	f, err := os.Create(jarPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	err = filepath.Walk(rootDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(rootDir, path)
		if err != nil {
			return err
		}
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func copyDirContents(t *testing.T, srcDir, dstDir string) {
	t.Helper()
	err := filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dstDir, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0600)
	})
	if err != nil {
		t.Fatal(err)
	}
}
