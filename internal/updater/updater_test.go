package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func makeTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0755,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
		ok   bool
	}{
		{"0.1.0", "v0.2.0", -1, true},
		{"v0.2.0", "0.2.0", 0, true},
		{"1.0.0", "0.9.9", 1, true},
		{"0.2.0-rc.1", "0.2.0", -1, true},
		{"dev", "v0.1.0", 0, false},
	}
	for _, tc := range cases {
		got, ok := CompareVersions(tc.a, tc.b)
		if got != tc.want || ok != tc.ok {
			t.Errorf("CompareVersions(%q, %q) = (%d, %v), want (%d, %v)", tc.a, tc.b, got, ok, tc.want, tc.ok)
		}
	}
}

func TestRunUpdatesFromTarGzArchiveWithChecksum(t *testing.T) {
	newBin := []byte("#!/bin/sh\necho v0.2.0\n")
	archive := makeTarGz(t, map[string][]byte{
		"README.md": []byte("# Tavi\n"),
		"tavi":      newBin,
	})
	assetName := "tavi-darwin-arm64.tar.gz"
	checksums := fmt.Sprintf("%s  %s\n", sha256Hex(archive), assetName)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/devloom1024/tavi/releases/latest":
			http.Redirect(w, r, "/devloom1024/tavi/releases/tag/v0.2.0", http.StatusFound)
		case "/devloom1024/tavi/releases/download/v0.2.0/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		case "/devloom1024/tavi/releases/download/v0.2.0/" + assetName:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "tavi")
	if err := os.WriteFile(exe, []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}

	res, err := Run(context.Background(), Options{
		CurrentVersion: "0.1.0",
		BaseURL:        srv.URL,
		APIBaseURL:     srv.URL,
		GOOS:           "darwin",
		GOARCH:         "arm64",
		ExecutablePath: exe,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Updated || res.TargetVersion != "v0.2.0" || res.AssetName != assetName {
		t.Fatalf("unexpected result: %+v", res)
	}
	got, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(got, newBin) {
		t.Fatalf("binary not replaced: got=%q err=%v", got, err)
	}
}

func TestRunUpdatesFromZipArchiveOnWindowsLayout(t *testing.T) {
	newBin := []byte("MZ-new-windows-binary")
	archive := makeZip(t, map[string][]byte{
		"README.md": []byte("# Tavi\n"),
		"tavi.exe":  newBin,
	})
	assetName := "tavi-windows-amd64.zip"
	checksums := fmt.Sprintf("%s  %s\n", sha256Hex(archive), assetName)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/devloom1024/tavi/releases/download/v0.2.0/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		case "/devloom1024/tavi/releases/download/v0.2.0/" + assetName:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "tavi.exe")
	if err := os.WriteFile(exe, []byte("old-exe"), 0755); err != nil {
		t.Fatal(err)
	}

	res, err := Run(context.Background(), Options{
		CurrentVersion: "0.1.0",
		TargetVersion:  "0.2.0",
		BaseURL:        srv.URL,
		APIBaseURL:     srv.URL,
		GOOS:           "windows",
		GOARCH:         "amd64",
		ExecutablePath: exe,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Updated || res.TargetVersion != "v0.2.0" || res.AssetName != assetName {
		t.Fatalf("unexpected result: %+v", res)
	}
	got, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(got, newBin) {
		t.Fatalf("binary not replaced: got=%q err=%v", got, err)
	}
}

func TestRunFallsBackToRawBinaryAsset(t *testing.T) {
	rawBin := []byte("raw-v0.1.0-binary")
	assetName := "tavi-linux-amd64"
	checksums := fmt.Sprintf("%s  %s\n", sha256Hex(rawBin), assetName)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/devloom1024/tavi/releases/download/v0.1.0/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		case "/devloom1024/tavi/releases/download/v0.1.0/" + assetName:
			_, _ = w.Write(rawBin)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	exe := filepath.Join(t.TempDir(), "tavi")
	if err := os.WriteFile(exe, []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}

	res, err := Run(context.Background(), Options{
		CurrentVersion: "dev",
		TargetVersion:  "v0.1.0",
		BaseURL:        srv.URL,
		APIBaseURL:     srv.URL,
		GOOS:           "linux",
		GOARCH:         "amd64",
		ExecutablePath: exe,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Updated || res.AssetName != assetName {
		t.Fatalf("unexpected result: %+v", res)
	}
	got, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(got, rawBin) {
		t.Fatalf("raw binary not installed: got=%q err=%v", got, err)
	}
}

func TestRunRejectsChecksumMismatchWithoutOverwriting(t *testing.T) {
	assetName := "tavi-linux-amd64.tar.gz"
	archive := makeTarGz(t, map[string][]byte{"tavi": []byte("tampered")})
	badChecksums := strings.Repeat("a", 64) + "  " + assetName + "\n"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/devloom1024/tavi/releases/latest":
			http.Redirect(w, r, "/devloom1024/tavi/releases/tag/v0.2.0", http.StatusFound)
		case "/devloom1024/tavi/releases/download/v0.2.0/checksums.txt":
			_, _ = w.Write([]byte(badChecksums))
		case "/devloom1024/tavi/releases/download/v0.2.0/" + assetName:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	exe := filepath.Join(t.TempDir(), "tavi")
	if err := os.WriteFile(exe, []byte("original"), 0755); err != nil {
		t.Fatal(err)
	}

	_, err := Run(context.Background(), Options{
		CurrentVersion: "0.1.0",
		BaseURL:        srv.URL,
		APIBaseURL:     srv.URL,
		GOOS:           "linux",
		GOARCH:         "amd64",
		ExecutablePath: exe,
		HTTPClient:     srv.Client(),
	})
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "original" {
		t.Fatalf("executable was modified after checksum failure: %q", got)
	}
}

func TestRunCheckOnlyAndUpToDateAndDevGuard(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/devloom1024/tavi/releases/latest" {
			http.Redirect(w, r, "/devloom1024/tavi/releases/tag/v0.2.0", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	check, err := Run(context.Background(), Options{
		CurrentVersion: "0.1.0",
		CheckOnly:      true,
		BaseURL:        srv.URL,
		APIBaseURL:     srv.URL,
		GOOS:           "linux",
		GOARCH:         "amd64",
		HTTPClient:     srv.Client(),
	})
	if err != nil || !check.UpdateAvailable || check.Updated || check.TargetVersion != "v0.2.0" {
		t.Fatalf("unexpected check result: %+v, %v", check, err)
	}

	upToDate, err := Run(context.Background(), Options{
		CurrentVersion: "0.2.0",
		BaseURL:        srv.URL,
		APIBaseURL:     srv.URL,
		GOOS:           "linux",
		GOARCH:         "amd64",
		HTTPClient:     srv.Client(),
	})
	if err != nil || !upToDate.UpToDate || upToDate.Updated {
		t.Fatalf("expected up-to-date result: %+v, %v", upToDate, err)
	}

	if _, err := Run(context.Background(), Options{
		CurrentVersion: "dev",
		BaseURL:        srv.URL,
		APIBaseURL:     srv.URL,
		GOOS:           "linux",
		GOARCH:         "amd64",
		HTTPClient:     srv.Client(),
	}); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected dev guard error, got %v", err)
	}
}

func TestRunSupportsPrivateRepoAPIFallbackWithToken(t *testing.T) {
	newBin := []byte("private-release-binary")
	archive := makeTarGz(t, map[string][]byte{"tavi": newBin})
	assetName := "tavi-darwin-arm64.tar.gz"
	checksums := fmt.Sprintf("%s  %s\n", sha256Hex(archive), assetName)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/devloom1024/tavi/releases/latest":
			http.NotFound(w, r)
		case "/repos/devloom1024/tavi/releases/latest":
			if r.Header.Get("Authorization") != "Bearer secret-token" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			fmt.Fprintf(w, `{"tag_name":"v0.2.0","assets":[{"name":"checksums.txt","url":"%s/assets/1"},{"name":"%s","url":"%s/assets/2"}]}`, srv.URL, assetName, srv.URL)
		case "/assets/1":
			if r.Header.Get("Authorization") != "Bearer secret-token" || r.Header.Get("Accept") != "application/octet-stream" {
				http.Error(w, "bad headers", http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(checksums))
		case "/assets/2":
			if r.Header.Get("Authorization") != "Bearer secret-token" || r.Header.Get("Accept") != "application/octet-stream" {
				http.Error(w, "bad headers", http.StatusForbidden)
				return
			}
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	exe := filepath.Join(t.TempDir(), "tavi")
	if err := os.WriteFile(exe, []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}

	res, err := Run(context.Background(), Options{
		CurrentVersion: "0.1.0",
		BaseURL:        srv.URL,
		APIBaseURL:     srv.URL,
		Token:          "secret-token",
		GOOS:           "darwin",
		GOARCH:         "arm64",
		ExecutablePath: exe,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Updated || res.TargetVersion != "v0.2.0" {
		t.Fatalf("unexpected result: %+v", res)
	}
	got, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(got, newBin) {
		t.Fatalf("binary not replaced: got=%q err=%v", got, err)
	}
}
