package javarun

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"tavi/internal/i18n"
)

type ShortenMode string

const (
	ShortenAuto     ShortenMode = "auto"
	ShortenNone     ShortenMode = "none"
	ShortenArgfile  ShortenMode = "argfile"
	ShortenManifest ShortenMode = "manifest"
)

const (
	windowsCmdLineThreshold = 24_000
	unixCmdLineThreshold    = 100_000
	unixSingleArgThreshold  = 100_000
	manifestMaxLineBytes    = 70
)

type LaunchSpec struct {
	JavaCmd     string
	JavaHome    string
	JavaVersion string
	WorkDir     string
	JVMArgs     []string
	Classpath   []string
	Entry       string
	ProgramArgs []string
	Shorten     ShortenMode
}

type PreparedLaunch struct {
	Args     []string
	Strategy ShortenMode
	Cleanup  func()
}

type launchEnvironment struct {
	goos            string
	pathListSep     string
	windowsLimit    int
	unixLimit       int
	unixSingleLimit int
	detectMajor     func(ctx context.Context, javaCmd, javaHome, versionHint string) int
	isDir           func(path string) bool
	absPath         func(path string) (string, error)
}

func defaultLaunchEnv() launchEnvironment {
	return launchEnvironment{
		goos:            runtime.GOOS,
		pathListSep:     string(os.PathListSeparator),
		windowsLimit:    windowsCmdLineThreshold,
		unixLimit:       unixCmdLineThreshold,
		unixSingleLimit: unixSingleArgThreshold,
		detectMajor:     detectJavaMajor,
		isDir: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.IsDir()
		},
		absPath: filepath.Abs,
	}
}

func ValidShortenMode(mode ShortenMode, kind Kind) bool {
	switch mode {
	case "", ShortenAuto, ShortenNone, ShortenArgfile:
		return true
	case ShortenManifest:
		return kind == Maven
	default:
		return false
	}
}

func PrepareLaunch(ctx context.Context, spec LaunchSpec) (PreparedLaunch, error) {
	return prepareLaunchWith(ctx, spec, defaultLaunchEnv())
}

func prepareLaunchWith(ctx context.Context, spec LaunchSpec, env launchEnvironment) (PreparedLaunch, error) {
	noop := func() {}
	mode := spec.Shorten
	if mode == "" {
		mode = ShortenAuto
	}

	directArgs := buildDirectJavaArgs(spec, env.pathListSep)
	switch mode {
	case ShortenNone:
		return PreparedLaunch{Args: directArgs, Strategy: ShortenNone, Cleanup: noop}, nil
	case ShortenAuto:
		if !exceedsCommandLineThreshold(env, spec.JavaCmd, directArgs) {
			return PreparedLaunch{Args: directArgs, Strategy: ShortenNone, Cleanup: noop}, nil
		}
		major := env.detectMajor(ctx, spec.JavaCmd, spec.JavaHome, spec.JavaVersion)
		if len(spec.Classpath) > 0 {
			joinedCP := strings.Join(spec.Classpath, env.pathListSep)
			// OpenJDK's native Windows launcher (args.c) reads @argfile using the system ANSI
			// code page rather than UTF-8. Fall back to a UTF-8 percent-encoded Pathing JAR
			// whenever Windows classpath entries contain non-ASCII characters.
			if major >= 9 && !(env.goos == "windows" && hasNonASCII(joinedCP)) {
				return prepareArgfileLaunch(spec, env, major, false)
			}
			return prepareManifestLaunch(spec, env, major, true)
		}
		if major == 0 || major >= 9 {
			return prepareArgfileLaunch(spec, env, major, false)
		}
		return PreparedLaunch{Args: directArgs, Strategy: ShortenNone, Cleanup: noop}, nil
	case ShortenArgfile:
		major := env.detectMajor(ctx, spec.JavaCmd, spec.JavaHome, spec.JavaVersion)
		return prepareArgfileLaunch(spec, env, major, true)
	case ShortenManifest:
		if len(spec.Classpath) == 0 {
			return PreparedLaunch{}, i18n.Errorf("shorten mode %q requires a classpath", mode)
		}
		return prepareManifestLaunch(spec, env, 0, false)
	default:
		return PreparedLaunch{}, i18n.Errorf("unsupported Java command-line shorten mode %q", mode)
	}
}

func buildDirectJavaArgs(spec LaunchSpec, listSep string) []string {
	args := make([]string, 0, len(spec.JVMArgs)+len(spec.ProgramArgs)+3)
	args = append(args, spec.JVMArgs...)
	if len(spec.Classpath) > 0 {
		args = append(args, "-cp", strings.Join(spec.Classpath, listSep))
	}
	if spec.Entry != "" {
		args = append(args, spec.Entry)
	}
	args = append(args, spec.ProgramArgs...)
	return args
}

func prepareArgfileLaunch(spec LaunchSpec, env launchEnvironment, _ int, force bool) (PreparedLaunch, error) {
	dir, err := os.MkdirTemp("", "tavi-java-launch-*")
	if err != nil {
		return PreparedLaunch{}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	argfilePath := filepath.Join(dir, "tavi-java.argfile")

	var fileArgs []string
	var cliArgs []string

	if len(spec.Classpath) > 0 {
		joinedCP := strings.Join(spec.Classpath, env.pathListSep)
		// Start by moving only -cp <classpath> into the argfile so JVM/program args stay visible.
		fileArgs = []string{"-cp", joinedCP}
		cliArgs = make([]string, 0, len(spec.JVMArgs)+len(spec.ProgramArgs)+2)
		cliArgs = append(cliArgs, spec.JVMArgs...)
		cliArgs = append(cliArgs, "@"+argfilePath)
		if spec.Entry != "" {
			cliArgs = append(cliArgs, spec.Entry)
		}
		cliArgs = append(cliArgs, spec.ProgramArgs...)

		// If the remaining CLI is still too long, expand the argfile to include JVM and/or program args
		// (keeping non-ASCII args on the native UTF-16 Windows command line when possible).
		if exceedsCommandLineThreshold(env, spec.JavaCmd, cliArgs) {
			canMoveJVM := env.goos != "windows" || !sliceHasNonASCII(spec.JVMArgs)
			canMoveTail := env.goos != "windows" || (!hasNonASCII(spec.Entry) && !sliceHasNonASCII(spec.ProgramArgs))
			if canMoveJVM {
				fileArgs = append(append([]string(nil), spec.JVMArgs...), "-cp", joinedCP)
				cliArgs = make([]string, 0, len(spec.ProgramArgs)+2)
				cliArgs = append(cliArgs, "@"+argfilePath)
				if spec.Entry != "" {
					cliArgs = append(cliArgs, spec.Entry)
				}
				cliArgs = append(cliArgs, spec.ProgramArgs...)
			}
			if exceedsCommandLineThreshold(env, spec.JavaCmd, cliArgs) && (canMoveTail || force) {
				if canMoveJVM || force {
					fileArgs = buildDirectJavaArgs(spec, env.pathListSep)
					cliArgs = []string{"@" + argfilePath}
				}
			}
		}
	} else {
		// Source mode: offload JVM args first if Entry/ProgramArgs have non-ASCII on Windows;
		// otherwise move the entire invocation into the argfile.
		if env.goos == "windows" && !force && !sliceHasNonASCII(spec.JVMArgs) && (hasNonASCII(spec.Entry) || sliceHasNonASCII(spec.ProgramArgs)) && len(spec.JVMArgs) > 0 {
			fileArgs = append([]string(nil), spec.JVMArgs...)
			cliArgs = make([]string, 0, len(spec.ProgramArgs)+2)
			cliArgs = append(cliArgs, "@"+argfilePath)
			if spec.Entry != "" {
				cliArgs = append(cliArgs, spec.Entry)
			}
			cliArgs = append(cliArgs, spec.ProgramArgs...)
			if exceedsCommandLineThreshold(env, spec.JavaCmd, cliArgs) {
				fileArgs = buildDirectJavaArgs(spec, env.pathListSep)
				cliArgs = []string{"@" + argfilePath}
			}
		} else {
			fileArgs = buildDirectJavaArgs(spec, env.pathListSep)
			cliArgs = []string{"@" + argfilePath}
		}
	}

	if err := os.WriteFile(argfilePath, []byte(formatArgfile(fileArgs)), 0600); err != nil {
		cleanup()
		return PreparedLaunch{}, err
	}
	return PreparedLaunch{
		Args:     cliArgs,
		Strategy: ShortenArgfile,
		Cleanup:  cleanup,
	}, nil
}

func prepareManifestLaunch(spec LaunchSpec, env launchEnvironment, major int, allowCompanionArgfile bool) (PreparedLaunch, error) {
	dir, err := os.MkdirTemp("", "tavi-java-launch-*")
	if err != nil {
		return PreparedLaunch{}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	jarPath := filepath.Join(dir, "tavi-classpath.jar")

	manifest, err := buildClasspathManifest(spec.Classpath, env)
	if err != nil {
		cleanup()
		return PreparedLaunch{}, err
	}
	if err := writePathingJar(jarPath, manifest); err != nil {
		cleanup()
		return PreparedLaunch{}, err
	}

	cliArgs := make([]string, 0, len(spec.JVMArgs)+len(spec.ProgramArgs)+3)
	cliArgs = append(cliArgs, spec.JVMArgs...)
	cliArgs = append(cliArgs, "-cp", jarPath)
	if spec.Entry != "" {
		cliArgs = append(cliArgs, spec.Entry)
	}
	cliArgs = append(cliArgs, spec.ProgramArgs...)

	// If JVM or program arguments themselves still overflow after shortening the classpath,
	// combine the Pathing JAR with a companion @argfile on JDK 9+.
	if allowCompanionArgfile && major >= 9 && exceedsCommandLineThreshold(env, spec.JavaCmd, cliArgs) {
		canMoveJVM := env.goos != "windows" || (!sliceHasNonASCII(spec.JVMArgs) && !hasNonASCII(jarPath))
		canMoveTail := env.goos != "windows" || (!hasNonASCII(spec.Entry) && !sliceHasNonASCII(spec.ProgramArgs))
		if canMoveJVM {
			argfilePath := filepath.Join(dir, "tavi-java.argfile")
			fileArgs := append(append([]string(nil), spec.JVMArgs...), "-cp", jarPath)
			nextCLI := make([]string, 0, len(spec.ProgramArgs)+2)
			nextCLI = append(nextCLI, "@"+argfilePath)
			if spec.Entry != "" {
				nextCLI = append(nextCLI, spec.Entry)
			}
			nextCLI = append(nextCLI, spec.ProgramArgs...)
			if exceedsCommandLineThreshold(env, spec.JavaCmd, nextCLI) && canMoveTail {
				if spec.Entry != "" {
					fileArgs = append(fileArgs, spec.Entry)
				}
				fileArgs = append(fileArgs, spec.ProgramArgs...)
				nextCLI = []string{"@" + argfilePath}
			}
			if err := os.WriteFile(argfilePath, []byte(formatArgfile(fileArgs)), 0600); err != nil {
				cleanup()
				return PreparedLaunch{}, err
			}
			cliArgs = nextCLI
		}
	}

	return PreparedLaunch{
		Args:     cliArgs,
		Strategy: ShortenManifest,
		Cleanup:  cleanup,
	}, nil
}

func exceedsCommandLineThreshold(env launchEnvironment, executable string, args []string) bool {
	if env.goos == "windows" {
		return windowsCommandLineLength(executable, args) > env.windowsLimit
	}
	total := len(executable) + 1
	for _, arg := range args {
		if len(arg) > env.unixSingleLimit {
			return true
		}
		total += len(arg) + 1
	}
	return total > env.unixLimit
}

// windowsCommandLineLength estimates the UTF-16 code-unit length passed to CreateProcessW
// (including the terminating NUL), matching Go's syscall.EscapeArg quoting rules.
func windowsCommandLineLength(executable string, args []string) int {
	total := utf16Len(escapeWindowsArg(executable))
	for _, arg := range args {
		total += 1 + utf16Len(escapeWindowsArg(arg))
	}
	return total + 1
}

func escapeWindowsArg(s string) string {
	if s == "" {
		return `""`
	}
	needsQuote := strings.ContainsAny(s, " \t")
	var b strings.Builder
	b.Grow(len(s) + 2)
	if needsQuote {
		b.WriteByte('"')
	}
	slashes := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			slashes++
		case '"':
			for j := 0; j < slashes*2+1; j++ {
				b.WriteByte('\\')
			}
			b.WriteByte('"')
			slashes = 0
		default:
			for j := 0; j < slashes; j++ {
				b.WriteByte('\\')
			}
			b.WriteByte(s[i])
			slashes = 0
		}
	}
	if needsQuote {
		for j := 0; j < slashes*2; j++ {
			b.WriteByte('\\')
		}
		b.WriteByte('"')
	} else {
		for j := 0; j < slashes; j++ {
			b.WriteByte('\\')
		}
	}
	return b.String()
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r1, _ := utf16.EncodeRune(r); r1 != '\uFFFD' {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func hasNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return true
		}
	}
	return false
}

func sliceHasNonASCII(values []string) bool {
	for _, v := range values {
		if hasNonASCII(v) {
			return true
		}
	}
	return false
}

// formatArgfile formats arguments for OpenJDK @argfile (JEP 222 / args.c).
// Each argument is quoted on its own line with backslashes, quotes, and control
// characters escaped so Windows paths like C:\Users\new\test.jar are never mangled.
func formatArgfile(args []string) string {
	var b strings.Builder
	for _, arg := range args {
		b.WriteString(formatArgfileToken(arg))
		b.WriteByte('\n')
	}
	return b.String()
}

func formatArgfileToken(arg string) string {
	var b strings.Builder
	b.Grow(len(arg) + 2)
	b.WriteByte('"')
	for i := 0; i < len(arg); i++ {
		switch arg[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\f':
			b.WriteString(`\f`)
		default:
			b.WriteByte(arg[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

func buildClasspathManifest(entries []string, env launchEnvironment) ([]byte, error) {
	uris := make([]string, 0, len(entries))
	for _, entry := range entries {
		resolved := entry
		if env.absPath != nil && !isAbsolutePathForOS(entry, env.goos) {
			abs, err := env.absPath(entry)
			if err != nil {
				return nil, err
			}
			resolved = abs
		}
		isDir := env.isDir != nil && env.isDir(resolved)
		uris = append(uris, pathToManifestURI(resolved, isDir, env.goos))
	}
	var b strings.Builder
	b.WriteString("Manifest-Version: 1.0\r\n")
	b.WriteString(wrapManifestAttribute("Class-Path", strings.Join(uris, " ")))
	b.WriteString("\r\n")
	return []byte(b.String()), nil
}

func writePathingJar(jarPath string, manifest []byte) error {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	header := &zip.FileHeader{
		Name:   "META-INF/MANIFEST.MF",
		Method: zip.Store,
	}
	w, err := zw.CreateHeader(header)
	if err != nil {
		return err
	}
	if _, err := w.Write(manifest); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return os.WriteFile(jarPath, buf.Bytes(), 0600)
}

// wrapManifestAttribute formats a JAR manifest attribute respecting the 72-byte
// line length limit (using 70 bytes for margin) with "\r\n " continuations.
func wrapManifestAttribute(name, value string) string {
	full := name + ": " + value
	var b strings.Builder
	first := true
	for len(full) > 0 {
		limit := manifestMaxLineBytes
		if !first {
			b.WriteString("\r\n ")
			limit = manifestMaxLineBytes - 1
		}
		first = false
		if len(full) <= limit {
			b.WriteString(full)
			break
		}
		cut := limit
		for cut > 0 && !utf8.RuneStart(full[cut]) {
			cut--
		}
		if cut == 0 {
			_, size := utf8.DecodeRuneInString(full)
			cut = size
		}
		b.WriteString(full[:cut])
		full = full[cut:]
	}
	b.WriteString("\r\n")
	return b.String()
}

func isAbsolutePathForOS(path, goos string) bool {
	if goos == "windows" {
		if strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") {
			return true
		}
		return len(path) >= 3 && isASCIIAlpha(path[0]) && path[1] == ':' && (path[2] == '\\' || path[2] == '/')
	}
	return strings.HasPrefix(path, "/")
}

func pathToManifestURI(path string, isDir bool, goos string) string {
	slashed := path
	if goos == "windows" {
		slashed = strings.ReplaceAll(path, `\`, "/")
	}

	var b strings.Builder
	switch {
	case goos == "windows" && strings.HasPrefix(slashed, "//"):
		// UNC path: \\server\share\dir\file.jar -> file://server/share/dir/file.jar
		rest := strings.TrimPrefix(slashed, "//")
		parts := strings.Split(rest, "/")
		b.WriteString("file://")
		if len(parts) > 0 {
			b.WriteString(parts[0])
			for _, seg := range parts[1:] {
				if seg == "" {
					continue
				}
				b.WriteByte('/')
				b.WriteString(encodeManifestURISegment(seg))
			}
		}
	case goos == "windows" && len(slashed) >= 2 && isASCIIAlpha(slashed[0]) && slashed[1] == ':':
		// Windows drive path: C:/Users/name/app.jar -> file:///C:/Users/name/app.jar
		b.WriteString("file:///")
		b.WriteString(slashed[:2])
		rest := strings.TrimPrefix(slashed[2:], "/")
		for _, seg := range strings.Split(rest, "/") {
			if seg == "" {
				continue
			}
			b.WriteByte('/')
			b.WriteString(encodeManifestURISegment(seg))
		}
	default:
		// POSIX path: /Users/name/app.jar -> file:///Users/name/app.jar
		b.WriteString("file:///")
		trimmed := strings.TrimPrefix(slashed, "/")
		first := true
		for _, seg := range strings.Split(trimmed, "/") {
			if seg == "" {
				continue
			}
			if !first {
				b.WriteByte('/')
			}
			first = false
			b.WriteString(encodeManifestURISegment(seg))
		}
	}

	uri := b.String()
	if isDir && !strings.HasSuffix(uri, "/") {
		uri += "/"
	}
	return uri
}

func encodeManifestURISegment(seg string) string {
	var b strings.Builder
	b.Grow(len(seg))
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if isManifestURISafeByte(c) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func isManifestURISafeByte(c byte) bool {
	switch {
	case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		return true
	case c == '-', c == '.', c == '_', c == '~':
		return true
	case c == '!', c == '$', c == '&', c == '\'', c == '(', c == ')', c == '*', c == '+', c == ',', c == ';', c == '=', c == '@':
		return true
	default:
		return false
	}
}

func isASCIIAlpha(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func detectJavaMajor(ctx context.Context, javaCmd, javaHome, versionHint string) int {
	if major := parseJavaMajor(versionHint); major > 0 {
		return major
	}
	if home := resolveJDKHomeForProbe(javaCmd, javaHome); home != "" {
		if major := readReleaseJavaMajor(filepath.Join(home, "release")); major > 0 {
			return major
		}
	}
	if javaCmd == "" {
		return 0
	}
	output, err := exec.CommandContext(ctx, javaCmd, "-version").CombinedOutput()
	if err != nil && len(output) == 0 {
		return 0
	}
	return parseJavaVersionOutput(string(output))
}

func resolveJDKHomeForProbe(javaCmd, javaHome string) string {
	if javaHome != "" {
		return javaHome
	}
	if javaCmd == "" {
		return ""
	}
	resolved := javaCmd
	if realPath, err := filepath.EvalSymlinks(javaCmd); err == nil {
		resolved = realPath
	}
	binDir := filepath.Dir(resolved)
	if strings.EqualFold(filepath.Base(binDir), "bin") {
		return filepath.Dir(binDir)
	}
	return ""
}

func readReleaseJavaMajor(releasePath string) int {
	f, err := os.Open(releasePath)
	if err != nil {
		return 0
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "JAVA_VERSION=") {
			continue
		}
		raw := strings.Trim(strings.TrimPrefix(line, "JAVA_VERSION="), `"'`)
		return parseJavaMajor(raw)
	}
	return 0
}

var javaVersionQuoteRe = regexp.MustCompile(`version\s+"([^"]+)"`)

func parseJavaVersionOutput(output string) int {
	if matches := javaVersionQuoteRe.FindStringSubmatch(output); len(matches) >= 2 {
		return parseJavaMajor(matches[1])
	}
	return 0
}

func parseJavaMajor(raw string) int {
	v := strings.TrimSpace(raw)
	if v == "" {
		return 0
	}
	if strings.HasPrefix(v, "1.") {
		v = strings.TrimPrefix(v, "1.")
	}
	end := 0
	for end < len(v) && v[end] >= '0' && v[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	major, err := strconv.Atoi(v[:end])
	if err != nil || major <= 0 {
		return 0
	}
	return major
}
