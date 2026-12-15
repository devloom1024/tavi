package updater

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"tavi/internal/i18n"
)

const (
	DefaultRepo       = "devloom1024/tavi"
	DefaultBaseURL    = "https://github.com"
	DefaultAPIBaseURL = "https://api.github.com"

	maxChecksumsBytes = 1 << 20   // 1 MiB
	maxAssetBytes     = 256 << 20 // 256 MiB
)

type Options struct {
	CurrentVersion string
	TargetVersion  string
	CheckOnly      bool
	Force          bool
	ProxyURL       string
	NoProxy        bool
	Repo           string
	BaseURL        string
	APIBaseURL     string
	Token          string
	GOOS           string
	GOARCH         string
	ExecutablePath string
	HTTPClient     *http.Client
}

type Result struct {
	CurrentVersion  string
	TargetVersion   string
	Updated         bool
	UpToDate        bool
	UpdateAvailable bool
	ExecutablePath  string
	AssetName       string
	ProxyURL        string
	ProxySource     string
}

type semver struct {
	major int
	minor int
	patch int
	pre   string
}

func parseSemver(raw string) (semver, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return semver{}, false
	}
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	nums := make([]int, 3)
	for i, part := range parts {
		if part == "" {
			return semver{}, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return semver{}, false
		}
		nums[i] = n
	}
	return semver{major: nums[0], minor: nums[1], patch: nums[2], pre: pre}, true
}

// CompareVersions compares two SemVer strings (with or without a leading "v").
// It returns -1 if a < b, 0 if a == b, 1 if a > b, and ok == false if either is not valid SemVer.
func CompareVersions(a, b string) (int, bool) {
	va, oka := parseSemver(a)
	vb, okb := parseSemver(b)
	if !oka || !okb {
		return 0, false
	}
	if va.major != vb.major {
		return cmpInt(va.major, vb.major), true
	}
	if va.minor != vb.minor {
		return cmpInt(va.minor, vb.minor), true
	}
	if va.patch != vb.patch {
		return cmpInt(va.patch, vb.patch), true
	}
	if va.pre == vb.pre {
		return 0, true
	}
	if va.pre == "" {
		return 1, true
	}
	if vb.pre == "" {
		return -1, true
	}
	return strings.Compare(va.pre, vb.pre), true
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	return 1
}

// NormalizeTag formats a version string with a leading "v" when non-empty.
func NormalizeTag(version string) string {
	v := strings.TrimSpace(version)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "v") {
		return v
	}
	return "v" + v
}

func formatDisplayVersion(version string) string {
	v := strings.TrimSpace(version)
	if v == "" {
		return "dev"
	}
	if _, ok := parseSemver(v); ok {
		return NormalizeTag(v)
	}
	return v
}

func validateTargetTag(tag string) error {
	if tag == "" || strings.ContainsAny(tag, "/\\ \t\r\n?#") || strings.Contains(tag, "..") {
		return i18n.Errorf("invalid target version %q", tag)
	}
	return nil
}

func validatePlatform(goos, goarch string) error {
	switch goos + "/" + goarch {
	case "linux/amd64", "linux/arm64",
		"darwin/amd64", "darwin/arm64",
		"windows/amd64", "windows/arm64":
		return nil
	default:
		return i18n.Errorf("unsupported platform %s/%s", goos, goarch)
	}
}

func Run(ctx context.Context, opts Options) (Result, error) {
	repo := strings.TrimSpace(opts.Repo)
	if repo == "" {
		repo = DefaultRepo
	}
	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	apiBaseURL := strings.TrimRight(strings.TrimSpace(opts.APIBaseURL), "/")
	if apiBaseURL == "" {
		apiBaseURL = DefaultAPIBaseURL
	}
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if err := validatePlatform(goos, goarch); err != nil {
		return Result{}, err
	}

	client, proxyURL, proxySource, err := buildHTTPClient(ctx, opts, baseURL)
	if err != nil {
		return Result{}, err
	}
	token := strings.TrimSpace(opts.Token)
	if token == "" {
		token = githubToken()
	}

	currentDisplay := formatDisplayVersion(opts.CurrentVersion)
	var targetTag string
	var apiAssets map[string]string
	if strings.TrimSpace(opts.TargetVersion) != "" {
		targetTag = NormalizeTag(opts.TargetVersion)
		if err := validateTargetTag(targetTag); err != nil {
			return Result{}, err
		}
	} else {
		var err error
		targetTag, apiAssets, err = resolveLatestRelease(ctx, client, baseURL, apiBaseURL, repo, token)
		if err != nil {
			return Result{}, err
		}
	}

	cmp, comparable := CompareVersions(opts.CurrentVersion, targetTag)
	result := Result{
		CurrentVersion: currentDisplay,
		TargetVersion:  targetTag,
		ProxyURL:       proxyURL,
		ProxySource:    proxySource,
	}

	if opts.CheckOnly {
		if comparable {
			result.UpdateAvailable = cmp < 0
			result.UpToDate = cmp >= 0
		} else {
			result.UpdateAvailable = true
		}
		return result, nil
	}

	if strings.TrimSpace(opts.TargetVersion) == "" {
		if comparable {
			if cmp >= 0 && !opts.Force {
				result.UpToDate = true
				return result, nil
			}
		} else if !opts.Force {
			return result, i18n.Errorf("current build (%s) is not a release version; re-run with --force to update to %s", currentDisplay, targetTag)
		}
	} else if comparable && cmp == 0 && !opts.Force {
		result.UpToDate = true
		return result, nil
	}

	execPath := opts.ExecutablePath
	if execPath == "" {
		var err error
		execPath, err = resolveExecutablePath()
		if err != nil {
			return result, err
		}
	}
	result.ExecutablePath = execPath
	_ = os.Remove(execPath + ".old")

	downloadBase := fmt.Sprintf("%s/%s/releases/download/%s", baseURL, repo, url.PathEscape(targetTag))
	useAPI := len(apiAssets) > 0
	var checksums map[string]string
	if useAPI {
		if checksumsURL, ok := apiAssets["checksums.txt"]; ok {
			var err error
			checksums, err = fetchChecksums(ctx, client, checksumsURL, token, true)
			if err != nil {
				return result, err
			}
		} else {
			return result, i18n.Errorf("checksums.txt not found in release %s", targetTag)
		}
	} else {
		var err error
		checksums, err = fetchChecksums(ctx, client, downloadBase+"/checksums.txt", "", false)
		if err != nil && token != "" {
			if _, assets, apiErr := fetchReleaseByTag(ctx, client, apiBaseURL, repo, targetTag, token); apiErr == nil {
				if checksumsURL, ok := assets["checksums.txt"]; ok {
					checksums, err = fetchChecksums(ctx, client, checksumsURL, token, true)
					if err == nil {
						apiAssets = assets
						useAPI = true
					}
				}
			}
		}
		if err != nil {
			return result, err
		}
	}

	assetName, expectedHash, isArchive, err := selectAsset(checksums, goos, goarch)
	if err != nil {
		return result, err
	}
	result.AssetName = assetName

	tempDir, err := os.MkdirTemp("", "tavi-update-*")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(tempDir)

	assetPath := filepath.Join(tempDir, assetName)
	assetURL := downloadBase + "/" + url.PathEscape(assetName)
	assetToken := ""
	if useAPI {
		var ok bool
		assetURL, ok = apiAssets[assetName]
		if !ok {
			return result, i18n.Errorf("no release asset found in checksums.txt for %s/%s", goos, goarch)
		}
		assetToken = token
	}
	if err := downloadAndVerify(ctx, client, assetURL, assetPath, expectedHash, assetToken, useAPI); err != nil {
		return result, err
	}

	stagedFile, err := os.CreateTemp(filepath.Dir(execPath), ".tavi-update-*")
	if err != nil {
		return result, i18n.Errorf("prepare update in %q: %w", filepath.Dir(execPath), err)
	}
	stagedPath := stagedFile.Name()
	stagedFile.Close()
	defer func() {
		if stagedPath != "" {
			_ = os.Remove(stagedPath)
		}
	}()

	if isArchive {
		if err := extractBinary(assetPath, assetName, goos, stagedPath); err != nil {
			return result, err
		}
	} else {
		if err := copyFile(assetPath, stagedPath); err != nil {
			return result, err
		}
	}

	if err := replaceExecutable(execPath, stagedPath, goos); err != nil {
		return result, err
	}
	stagedPath = ""
	result.Updated = true
	return result, nil
}

func resolveExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", i18n.Errorf("resolve current executable path: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved, nil
	}
	return exe, nil
}

func resolveLatestRelease(ctx context.Context, client *http.Client, baseURL, apiBaseURL, repo, token string) (string, map[string]string, error) {
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	latestURL := fmt.Sprintf("%s/%s/releases/latest", baseURL, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("User-Agent", "tavi-updater")
	resp, err := noRedirect.Do(req)
	if err == nil {
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if loc := resp.Header.Get("Location"); loc != "" {
			if tag := extractTagFromLocation(loc); tag != "" {
				return tag, nil, nil
			}
		}
		if resp.StatusCode == http.StatusNotFound && token == "" {
			return "", nil, i18n.Errorf("no GitHub release found for %s", repo)
		}
	}

	// Fallback to GitHub Releases API (supports private repos with GH_TOKEN / GITHUB_TOKEN).
	tag, assets, apiErr := fetchReleaseAPI(ctx, client, fmt.Sprintf("%s/repos/%s/releases/latest", apiBaseURL, repo), repo, token)
	if apiErr != nil {
		if err != nil {
			return "", nil, i18n.Errorf("check latest release: %w", err)
		}
		return "", nil, apiErr
	}
	return tag, assets, nil
}

func fetchReleaseByTag(ctx context.Context, client *http.Client, apiBaseURL, repo, tag, token string) (string, map[string]string, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/releases/tags/%s", apiBaseURL, repo, url.PathEscape(tag))
	return fetchReleaseAPI(ctx, client, endpoint, repo, token)
}

func fetchReleaseAPI(ctx context.Context, client *http.Client, apiURL, repo, token string) (string, map[string]string, error) {
	apiReq, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "", nil, err
	}
	apiReq.Header.Set("Accept", "application/vnd.github+json")
	apiReq.Header.Set("User-Agent", "tavi-updater")
	if token != "" {
		apiReq.Header.Set("Authorization", "Bearer "+token)
	}
	apiResp, err := client.Do(apiReq)
	if err != nil {
		return "", nil, i18n.Errorf("check latest release: %w", err)
	}
	defer apiResp.Body.Close()
	if apiResp.StatusCode == http.StatusNotFound {
		return "", nil, i18n.Errorf("no GitHub release found for %s", repo)
	}
	if apiResp.StatusCode != http.StatusOK {
		return "", nil, i18n.Errorf("check latest release failed with HTTP %d", apiResp.StatusCode)
	}
	var payload struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(apiResp.Body, maxChecksumsBytes)).Decode(&payload); err != nil {
		return "", nil, i18n.Errorf("parse latest release metadata: %w", err)
	}
	if payload.TagName == "" {
		return "", nil, i18n.Errorf("no GitHub release found for %s", repo)
	}
	assets := make(map[string]string, len(payload.Assets))
	for _, asset := range payload.Assets {
		if asset.Name != "" && asset.URL != "" {
			assets[asset.Name] = asset.URL
		}
	}
	return payload.TagName, assets, nil
}

func extractTagFromLocation(location string) string {
	parsed, err := url.Parse(location)
	if err != nil {
		return ""
	}
	const marker = "/releases/tag/"
	idx := strings.Index(parsed.Path, marker)
	if idx < 0 {
		return ""
	}
	tag := strings.Trim(parsed.Path[idx+len(marker):], "/")
	if tag == "" || strings.Contains(tag, "/") {
		return ""
	}
	return tag
}

func githubToken() string {
	if token := strings.TrimSpace(os.Getenv("GH_TOKEN")); token != "" {
		return token
	}
	return strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
}

func fetchChecksums(ctx context.Context, client *http.Client, checksumsURL, token string, octetStream bool) (map[string]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "tavi-updater")
	if octetStream {
		req.Header.Set("Accept", "application/octet-stream")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, i18n.Errorf("download checksums.txt: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, i18n.Errorf("download checksums.txt failed with HTTP %d", resp.StatusCode)
	}
	return parseChecksums(io.LimitReader(resp.Body, maxChecksumsBytes))
}

func parseChecksums(r io.Reader) (map[string]string, error) {
	result := map[string]string{}
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(fields[0])
		if len(hash) != 64 {
			continue
		}
		if _, err := hex.DecodeString(hash); err != nil {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		result[name] = hash
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, i18n.Errorf("checksums.txt contains no valid SHA-256 entries")
	}
	return result, nil
}

func selectAsset(checksums map[string]string, goos, goarch string) (name, hash string, isArchive bool, err error) {
	var archiveName, rawName string
	if goos == "windows" {
		archiveName = fmt.Sprintf("tavi-%s-%s.zip", goos, goarch)
		rawName = fmt.Sprintf("tavi-%s-%s.exe", goos, goarch)
	} else {
		archiveName = fmt.Sprintf("tavi-%s-%s.tar.gz", goos, goarch)
		rawName = fmt.Sprintf("tavi-%s-%s", goos, goarch)
	}
	if h, ok := checksums[archiveName]; ok {
		return archiveName, h, true, nil
	}
	if h, ok := checksums[rawName]; ok {
		return rawName, h, false, nil
	}
	return "", "", false, i18n.Errorf("no release asset found in checksums.txt for %s/%s", goos, goarch)
}

func downloadAndVerify(ctx context.Context, client *http.Client, assetURL, destPath, expectedHash, token string, octetStream bool) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "tavi-updater")
	if octetStream {
		req.Header.Set("Accept", "application/octet-stream")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return i18n.Errorf("download release asset: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return i18n.Errorf("download release asset failed with HTTP %d", resp.StatusCode)
	}

	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, maxAssetBytes+1)
	written, copyErr := io.Copy(io.MultiWriter(out, hasher), limited)
	closeErr := out.Close()
	if copyErr != nil {
		return i18n.Errorf("download release asset: %w", copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if written > maxAssetBytes {
		return i18n.Errorf("release asset exceeds maximum allowed size")
	}

	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(actualHash, expectedHash) {
		return i18n.Errorf("SHA-256 checksum mismatch: expected %s, got %s", expectedHash, actualHash)
	}
	return nil
}

func extractBinary(archivePath, assetName, goos, destPath string) error {
	want := "tavi"
	if goos == "windows" {
		want = "tavi.exe"
	}
	switch {
	case strings.HasSuffix(assetName, ".tar.gz"):
		return extractFromTarGz(archivePath, want, destPath)
	case strings.HasSuffix(assetName, ".zip"):
		return extractFromZip(archivePath, want, destPath)
	default:
		return i18n.Errorf("unsupported archive format: %s", assetName)
	}
}

func extractFromTarGz(archivePath, want, destPath string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return i18n.Errorf("read release archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return i18n.Errorf("read release archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		clean := path.Clean(strings.ReplaceAll(hdr.Name, "\\", "/"))
		if strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
			continue
		}
		if path.Base(clean) != want {
			continue
		}
		return writeStreamToFile(tr, destPath)
	}
	return i18n.Errorf("release archive does not contain %s", want)
}

func extractFromZip(archivePath, want, destPath string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return i18n.Errorf("read release archive: %w", err)
	}
	defer zr.Close()

	for _, entry := range zr.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		clean := path.Clean(strings.ReplaceAll(entry.Name, "\\", "/"))
		if strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
			continue
		}
		if !strings.EqualFold(path.Base(clean), want) {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return err
		}
		err = writeStreamToFile(rc, destPath)
		rc.Close()
		return err
	}
	return i18n.Errorf("release archive does not contain %s", want)
}

func writeStreamToFile(r io.Reader, destPath string) error {
	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, io.LimitReader(r, maxAssetBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written > maxAssetBytes {
		return i18n.Errorf("extracted binary exceeds maximum allowed size")
	}
	return nil
}

func copyFile(srcPath, destPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeStreamToFile(in, destPath)
}

func replaceExecutable(targetPath, stagedPath, goos string) error {
	mode := os.FileMode(0755)
	if info, err := os.Stat(targetPath); err == nil {
		mode = info.Mode().Perm()
		if goos != "windows" {
			mode |= 0100
		}
	}
	if goos != "windows" {
		if err := os.Chmod(stagedPath, mode); err != nil {
			return err
		}
		if err := os.Rename(stagedPath, targetPath); err != nil {
			return i18n.Errorf("replace executable %q: %w", targetPath, err)
		}
		return nil
	}

	backupPath := targetPath + ".old"
	_ = os.Remove(backupPath)
	hadTarget := false
	if _, err := os.Stat(targetPath); err == nil {
		hadTarget = true
		if err := os.Rename(targetPath, backupPath); err != nil {
			return i18n.Errorf("replace executable %q: %w", targetPath, err)
		}
	}
	if err := os.Rename(stagedPath, targetPath); err != nil {
		if hadTarget {
			_ = os.Rename(backupPath, targetPath)
		}
		return i18n.Errorf("replace executable %q: %w", targetPath, err)
	}
	_ = os.Remove(backupPath)
	return nil
}
