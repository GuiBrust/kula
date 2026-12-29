package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
		ok   bool
	}{
		{"0.22.0", "0.23.0", -1, true},
		{"v0.23.0", "0.23.0", 0, true},
		{"0.23.1", "0.23.0", 1, true},
		{"0.23.0-beta", "0.23.0", -1, true},
		{"0.23.0", "0.23.0-dev", 1, true},
		{"", "0.23.0", 0, false},
		{"invalid", "0.23.0", 0, false},
	}
	for _, tc := range cases {
		got, ok := CompareVersions(tc.a, tc.b)
		if ok != tc.ok || got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = (%d, %v); want (%d, %v)", tc.a, tc.b, got, ok, tc.want, tc.ok)
		}
	}
}

func TestParseChecksumForAsset(t *testing.T) {
	validHash := strings.Repeat("a", 64)
	text := validHash + "  kula-0.23.0-amd64.tar.gz\n" +
		strings.Repeat("b", 64) + " *kula-0.23.0-arm64.tar.gz\n"

	got, err := ParseChecksumForAsset(text, "kula-0.23.0-arm64.tar.gz")
	if err != nil || got != strings.Repeat("b", 64) {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, strings.Repeat("b", 64))
	}

	if _, err := ParseChecksumForAsset(text, "kula-0.23.0-riscv64.tar.gz"); err == nil {
		t.Fatal("expected error for missing asset")
	}
}

func makeTestTarGz(t *testing.T, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: "kula/kula",
		Mode: 0o755,
		Size: int64(len(payload)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCheckAndApply(t *testing.T) {
	newBinary := []byte("#!/bin/sh\necho Kula v0.23.0\n")
	tarBytes := makeTestTarGz(t, newBinary)
	sum := sha256.Sum256(tarBytes)
	sumHex := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "0.23.0",
				"html_url":     srv.URL + "/tag/0.23.0",
				"published_at": "2026-12-25T15:57:41Z",
				"assets": []map[string]string{
					{"name": "kula-0.23.0-amd64.tar.gz", "browser_download_url": srv.URL + "/dl/kula.tar.gz"},
					{"name": "CHECKSUMS.sha256.txt", "browser_download_url": srv.URL + "/dl/CHECKSUMS.sha256.txt"},
				},
			})
		case "/dl/kula.tar.gz":
			_, _ = w.Write(tarBytes)
		case "/dl/CHECKSUMS.sha256.txt":
			_, _ = w.Write([]byte(sumHex + "  kula-0.23.0-amd64.tar.gz\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	info, err := Check(context.Background(), srv.Client(), srv.URL+"/releases/latest", "0.22.0", "amd64")
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !info.UpdateAvailable || info.LatestVersion != "0.23.0" {
		t.Fatalf("unexpected ReleaseInfo: %+v", info)
	}

	dir := t.TempDir()
	binPath := filepath.Join(dir, "kula")
	if err := os.WriteFile(binPath, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := Apply(context.Background(), srv.Client(), info, binPath); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	got, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, newBinary) {
		t.Fatalf("binary content mismatch: got %q, want %q", got, newBinary)
	}
}

func TestApplyRejectsBadChecksum(t *testing.T) {
	tarBytes := makeTestTarGz(t, []byte("new"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dl/kula.tar.gz":
			_, _ = w.Write(tarBytes)
		case "/dl/CHECKSUMS.sha256.txt":
			_, _ = w.Write([]byte(strings.Repeat("0", 64) + "  kula-0.23.0-amd64.tar.gz\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	binPath := filepath.Join(dir, "kula")
	if err := os.WriteFile(binPath, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	info := ReleaseInfo{
		LatestVersion: "0.23.0",
		AssetName:     "kula-0.23.0-amd64.tar.gz",
		AssetURL:      srv.URL + "/dl/kula.tar.gz",
		ChecksumsURL:  srv.URL + "/dl/CHECKSUMS.sha256.txt",
	}
	if err := Apply(context.Background(), srv.Client(), info, binPath); err == nil {
		t.Fatal("expected checksum mismatch error")
	}
	got, _ := os.ReadFile(binPath)
	if string(got) != "old" {
		t.Fatalf("original binary was modified on failure: %q", got)
	}
}
