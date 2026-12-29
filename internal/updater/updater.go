// Package updater checks GitHub Releases for newer Kula versions and
// performs SHA-256-verified standalone binary updates.
package updater

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DefaultLatestReleaseURL is the GitHub API endpoint for the latest Kula release.
const DefaultLatestReleaseURL = "https://api.github.com/repos/c0m4r/kula/releases/latest"

const (
	maxReleaseJSONBytes = 256 << 10
	maxChecksumsBytes   = 1 << 20
	maxArchiveBytes     = 128 << 20
)

// ReleaseInfo describes the latest release relative to the running version.
type ReleaseInfo struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version"`
	UpdateAvailable bool   `json:"update_available"`
	ReleaseURL      string `json:"release_url"`
	PublishedAt     string `json:"published_at,omitempty"`
	AssetName       string `json:"asset_name,omitempty"`
	AssetURL        string `json:"-"`
	ChecksumsURL    string `json:"-"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	HTMLURL     string        `json:"html_url"`
	PublishedAt string        `json:"published_at"`
	Assets      []githubAsset `json:"assets"`
}

type parsedVersion struct {
	parts []int
	pre   string
}

func parseVersion(v string) (parsedVersion, bool) {
	v = strings.TrimSpace(strings.TrimPrefix(v, "v"))
	if v == "" {
		return parsedVersion{}, false
	}
	mainPart, prePart, _ := strings.Cut(v, "-")
	rawParts := strings.Split(mainPart, ".")
	parts := make([]int, 0, len(rawParts))
	for _, p := range rawParts {
		if p == "" {
			return parsedVersion{}, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return parsedVersion{}, false
		}
		parts = append(parts, n)
	}
	return parsedVersion{parts: parts, pre: prePart}, true
}

// CompareVersions compares two version strings (e.g. "0.22.0" and "0.23.0").
// It returns -1 if a < b, 0 if a == b, 1 if a > b, and false if either is invalid.
func CompareVersions(a, b string) (int, bool) {
	va, okA := parseVersion(a)
	vb, okB := parseVersion(b)
	if !okA || !okB {
		return 0, false
	}
	maxLen := len(va.parts)
	if len(vb.parts) > maxLen {
		maxLen = len(vb.parts)
	}
	for i := 0; i < maxLen; i++ {
		var pa, pb int
		if i < len(va.parts) {
			pa = va.parts[i]
		}
		if i < len(vb.parts) {
			pb = vb.parts[i]
		}
		if pa < pb {
			return -1, true
		}
		if pa > pb {
			return 1, true
		}
	}
	switch {
	case va.pre == "" && vb.pre != "":
		return 1, true
	case va.pre != "" && vb.pre == "":
		return -1, true
	case va.pre < vb.pre:
		return -1, true
	case va.pre > vb.pre:
		return 1, true
	default:
		return 0, true
	}
}

// ParseChecksumForAsset extracts the expected lowercase SHA-256 hex digest
// for assetName from a CHECKSUMS.sha256.txt document.
func ParseChecksumForAsset(checksumsText, assetName string) (string, error) {
	if assetName == "" {
		return "", errors.New("asset name is empty")
	}
	for line := range strings.SplitSeq(checksumsText, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		if name != assetName {
			continue
		}
		if len(digest) != 64 {
			return "", fmt.Errorf("invalid sha256 length for %s", assetName)
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return "", fmt.Errorf("invalid sha256 hex for %s: %w", assetName, err)
		}
		return digest, nil
	}
	return "", fmt.Errorf("checksum for %s not found", assetName)
}

// DetectManagedInstall returns a human-readable reason when execPath is
// managed by a container, Snap, or OS package manager rather than standalone.
func DetectManagedInstall(execPath string) string {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "running inside a container; pull the updated image instead"
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return "running inside a container; pull the updated image instead"
	}
	if os.Getenv("SNAP") != "" || strings.HasPrefix(execPath, "/snap/") {
		return "managed by Snap; run 'snap refresh kula' instead"
	}
	if execPath == "/usr/bin/kula" {
		if _, err := os.Stat("/var/lib/dpkg/info/kula.list"); err == nil {
			return "managed by dpkg/apt; upgrade using your package manager instead"
		}
	}
	return ""
}

// Check queries apiURL for the latest release and compares it against currentVersion.
func Check(ctx context.Context, client *http.Client, apiURL, currentVersion, goarch string) (ReleaseInfo, error) {
	if apiURL == "" {
		apiURL = DefaultLatestReleaseURL
	}
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return ReleaseInfo{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "kula/"+strings.TrimPrefix(currentVersion, "v"))

	resp, err := client.Do(req)
	if err != nil {
		return ReleaseInfo{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return ReleaseInfo{}, fmt.Errorf("github api returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseJSONBytes))
	if err != nil {
		return ReleaseInfo{}, err
	}

	var rel githubRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return ReleaseInfo{}, fmt.Errorf("invalid release json: %w", err)
	}
	latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	if latest == "" {
		return ReleaseInfo{}, errors.New("release tag_name is empty")
	}

	cmp, ok := CompareVersions(currentVersion, latest)
	updateAvail := ok && cmp < 0
	assetName := fmt.Sprintf("kula-%s-%s.tar.gz", latest, goarch)

	info := ReleaseInfo{
		CurrentVersion:  strings.TrimPrefix(currentVersion, "v"),
		LatestVersion:   latest,
		UpdateAvailable: updateAvail,
		ReleaseURL:      rel.HTMLURL,
		PublishedAt:     rel.PublishedAt,
		AssetName:       assetName,
	}
	for _, a := range rel.Assets {
		switch a.Name {
		case assetName:
			info.AssetURL = a.BrowserDownloadURL
		case "CHECKSUMS.sha256.txt":
			info.ChecksumsURL = a.BrowserDownloadURL
		}
	}
	return info, nil
}

// Apply downloads the release tarball and CHECKSUMS.sha256.txt, verifies the
// SHA-256 digest, extracts the kula binary, and atomically replaces execPath.
func Apply(ctx context.Context, client *http.Client, info ReleaseInfo, execPath string) error {
	if client == nil {
		client = http.DefaultClient
	}
	if info.AssetURL == "" || info.ChecksumsURL == "" {
		return fmt.Errorf("release %s does not include %s and CHECKSUMS.sha256.txt", info.LatestVersion, info.AssetName)
	}

	resolvedPath, err := filepath.EvalSymlinks(execPath)
	if err != nil {
		return fmt.Errorf("resolving binary path: %w", err)
	}

	checksumsText, err := fetchText(ctx, client, info.ChecksumsURL, maxChecksumsBytes)
	if err != nil {
		return fmt.Errorf("downloading checksums: %w", err)
	}
	expectedHash, err := ParseChecksumForAsset(checksumsText, info.AssetName)
	if err != nil {
		return err
	}

	tarFile, err := os.CreateTemp("", "kula-update-*.tar.gz")
	if err != nil {
		return err
	}
	tarPath := tarFile.Name()
	defer func() { _ = os.Remove(tarPath) }()

	if err := downloadAndVerify(ctx, client, info.AssetURL, tarFile, expectedHash); err != nil {
		_ = tarFile.Close()
		return err
	}
	if err := tarFile.Close(); err != nil {
		return err
	}

	mode := os.FileMode(0o755)
	if st, err := os.Stat(resolvedPath); err == nil {
		mode = st.Mode().Perm()
	}

	dir := filepath.Dir(resolvedPath)
	tmpBin, err := os.CreateTemp(dir, ".kula.update-*")
	if err != nil {
		return fmt.Errorf("creating staging binary in %s: %w", dir, err)
	}
	tmpBinPath := tmpBin.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpBinPath)
		}
	}()

	if err := extractKulaBinary(tarPath, tmpBin); err != nil {
		_ = tmpBin.Close()
		return err
	}
	if err := tmpBin.Chmod(mode); err != nil {
		_ = tmpBin.Close()
		return err
	}
	if err := tmpBin.Sync(); err != nil {
		_ = tmpBin.Close()
		return err
	}
	if err := tmpBin.Close(); err != nil {
		return err
	}

	if err := os.Rename(tmpBinPath, resolvedPath); err != nil {
		return fmt.Errorf("replacing %s: %w", resolvedPath, err)
	}
	cleanupTmp = false
	return nil
}

func fetchText(ctx context.Context, client *http.Client, rawURL string, limit int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "kula-updater")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return string(b), err
}

func downloadAndVerify(ctx context.Context, client *http.Client, rawURL string, dst *os.File, expectedSHA256 string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "kula-updater")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d downloading %s", resp.StatusCode, rawURL)
	}

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(resp.Body, maxArchiveBytes+1))
	if err != nil {
		return err
	}
	if n > maxArchiveBytes {
		return fmt.Errorf("archive exceeds %d bytes", maxArchiveBytes)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != expectedSHA256 {
		return fmt.Errorf("sha256 mismatch: expected %s, got %s", expectedSHA256, got)
	}
	return nil
}

func extractKulaBinary(tarPath string, dst *os.File) error {
	f, err := os.Open(tarPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("opening gzip: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("reading tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if filepath.Base(filepath.Clean(hdr.Name)) != "kula" {
			continue
		}
		if hdr.Size <= 0 || hdr.Size > maxArchiveBytes {
			return fmt.Errorf("unexpected kula binary size: %d", hdr.Size)
		}
		if _, err := io.CopyN(dst, tr, hdr.Size); err != nil {
			return fmt.Errorf("extracting kula binary: %w", err)
		}
		return nil
	}
	return errors.New("kula binary not found in archive")
}
