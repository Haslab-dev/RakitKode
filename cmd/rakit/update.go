package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	defaultReleaseRepo    = "Haslab-dev/RakitKode"
	defaultReleaseAPIBase = "https://api.github.com"
)

type ghRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func cmdUpdate(args []string) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	targetVer := fs.String("version", "", "target release tag (e.g. v0.8.2); defaults to latest")
	checkOnly := fs.Bool("check", false, "check if a newer version is available without installing")
	force := fs.Bool("force", false, "reinstall even if already on the target version")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(os.Stderr, "rakit update: %v\n", err)
		return 2
	}

	exePath, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "rakit update: cannot locate current executable: %v\n", err)
		return 1
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	apiBase := strings.TrimRight(os.Getenv("RAKIT_RELEASE_API"), "/")
	if apiBase == "" {
		apiBase = defaultReleaseAPIBase
	}

	if err := runSelfUpdate(ctx, http.DefaultClient, apiBase, defaultReleaseRepo, Version, exePath, *targetVer, *checkOnly, *force, os.Stdout); err != nil {
		if errors.Is(err, os.ErrPermission) {
			fmt.Fprintf(os.Stderr, "rakit update: permission denied writing to %s (try: sudo rakit update)\n", exePath)
			return 1
		}
		fmt.Fprintf(os.Stderr, "rakit update: %v\n", err)
		return 1
	}
	return 0
}

func releaseAssetName(goos, goarch string) string {
	name := fmt.Sprintf("rakit-%s-%s", goos, goarch)
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

func runSelfUpdate(
	ctx context.Context,
	client *http.Client,
	apiBase string,
	repo string,
	currentVersion string,
	exePath string,
	targetVersion string,
	checkOnly bool,
	force bool,
	out io.Writer,
) error {
	rel, err := fetchRelease(ctx, client, apiBase, repo, targetVersion)
	if err != nil {
		return err
	}

	curNorm := strings.TrimPrefix(strings.TrimSpace(currentVersion), "v")
	relNorm := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	if !force && curNorm != "" && curNorm != "dev" && curNorm == relNorm {
		fmt.Fprintf(out, "rakit is already up to date (%s)\n", rel.TagName)
		return nil
	}
	if checkOnly {
		fmt.Fprintf(out, "Update available: %s -> %s\n", currentVersion, rel.TagName)
		return nil
	}

	wantAsset := releaseAssetName(runtime.GOOS, runtime.GOARCH)
	var assetURL, checksumURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case wantAsset:
			assetURL = a.BrowserDownloadURL
		case "checksums.txt":
			checksumURL = a.BrowserDownloadURL
		}
	}
	if assetURL == "" {
		return fmt.Errorf("release %s does not include asset %q", rel.TagName, wantAsset)
	}

	var expectedSHA string
	if checksumURL != "" {
		expectedSHA, err = fetchExpectedSHA256(ctx, client, checksumURL, wantAsset)
		if err != nil {
			return fmt.Errorf("fetch checksum: %w", err)
		}
	}

	fmt.Fprintf(out, "Downloading %s (%s)...\n", wantAsset, rel.TagName)
	tmpFile, err := os.CreateTemp(filepath.Dir(exePath), ".rakit-update-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	gotSHA, err := downloadAndHash(ctx, client, assetURL, tmpFile, out)
	if closeErr := tmpFile.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if expectedSHA != "" && !strings.EqualFold(gotSHA, expectedSHA) {
		return fmt.Errorf("checksum mismatch for %s: got %s, want %s", wantAsset, gotSHA, expectedSHA)
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return err
	}

	if err := replaceExecutable(tmpPath, exePath, runtime.GOOS); err != nil {
		return err
	}
	cleanupTmp = false
	fmt.Fprintf(out, "Updated rakit to %s (%s)\n", rel.TagName, exePath)
	return nil
}

func fetchRelease(ctx context.Context, client *http.Client, apiBase, repo, targetVersion string) (*ghRelease, error) {
	path := fmt.Sprintf("%s/repos/%s/releases/latest", apiBase, repo)
	if v := strings.TrimSpace(targetVersion); v != "" && v != "latest" {
		if !strings.HasPrefix(v, "v") {
			v = "v" + v
		}
		path = fmt.Sprintf("%s/repos/%s/releases/tags/%s", apiBase, repo, v)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "rakit-updater/"+Version)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("GitHub release lookup failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var rel ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, err
	}
	if rel.TagName == "" {
		return nil, fmt.Errorf("empty tag_name in release response")
	}
	return &rel, nil
}

func fetchExpectedSHA256(ctx context.Context, client *http.Client, checksumURL, assetName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "rakit-updater/"+Version)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "./") == assetName {
			return fields[0], nil
		}
	}
	return "", sc.Err()
}

func downloadAndHash(ctx context.Context, client *http.Client, url string, dst io.Writer, out io.Writer) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "rakit-updater/"+Version)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download failed (%d) for %s", resp.StatusCode, url)
	}
	h := sha256.New()
	pw := &progressWriter{total: resp.ContentLength, out: out}
	_, err = io.Copy(io.MultiWriter(dst, h, pw), resp.Body)
	pw.finish()
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type progressWriter struct {
	total   int64
	written int64
	last    time.Time
	out     io.Writer
	printed bool
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.written += int64(len(b))
	if p.out != nil && p.total > 0 && time.Since(p.last) >= 150*time.Millisecond {
		p.last = time.Now()
		pct := float64(p.written) * 100 / float64(p.total)
		if pct > 100 {
			pct = 100
		}
		fmt.Fprintf(p.out, "\r  progress: %5.1f%% (%.1f / %.1f MB)", pct, float64(p.written)/(1024*1024), float64(p.total)/(1024*1024))
		p.printed = true
	}
	return len(b), nil
}

func (p *progressWriter) finish() {
	if p.printed && p.out != nil {
		fmt.Fprintf(p.out, "\r  progress: 100.0%% (%.1f / %.1f MB)\n", float64(p.written)/(1024*1024), float64(p.total)/(1024*1024))
	}
}

func replaceExecutable(tmpPath, exePath, goos string) error {
	if goos == "windows" {
		oldPath := exePath + ".old"
		_ = os.Remove(oldPath)
		if err := os.Rename(exePath, oldPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Rename(tmpPath, exePath); err != nil {
			_ = os.Rename(oldPath, exePath)
			return err
		}
		return nil
	}
	return os.Rename(tmpPath, exePath)
}
