package cmd

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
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
	"time"

	"github.com/spf13/cobra"
)

const (
	defaultReleaseAPIBase = "https://api.github.com/repos/DanielTso/ccdeck/releases"
	maxMetadataBytes      = 1 << 20   // 1 MiB for release JSON and checksums.txt
	maxArchiveBytes       = 100 << 20 // 100 MiB for release tarball and extracted binary
)

type releaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName string         `json:"tag_name"`
	Assets  []releaseAsset `json:"assets"`
}

type updater struct {
	apiBase        string
	client         *http.Client
	currentVersion string
	goos           string
	goarch         string
	execPath       func() (string, error)
}

func newUpdater() *updater {
	return &updater{
		apiBase: defaultReleaseAPIBase,
		client: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: httpsCheckRedirect,
		},
		currentVersion: effectiveVersion(),
		goos:           runtime.GOOS,
		goarch:         runtime.GOARCH,
		execPath:       os.Executable,
	}
}

func httpsCheckRedirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refusing non-HTTPS redirect to %q", req.URL.Scheme)
	}
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return nil
}

func newUpdateCmd() *cobra.Command {
	var checkOnly bool
	var targetVersion string

	c := &cobra.Command{
		Use:   "update",
		Short: "Update ccdeck to the latest GitHub release",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return newUpdater().run(cmd.Context(), cmd.OutOrStdout(), checkOnly, targetVersion)
		},
	}
	c.Flags().BoolVar(&checkOnly, "check", false, "check whether a newer release is available without downloading or replacing the binary")
	c.Flags().StringVar(&targetVersion, "version", "", "install a specific release tag (e.g. v0.2.1)")
	return c
}

func (u *updater) run(ctx context.Context, out io.Writer, checkOnly bool, targetVersion string) error {
	rel, err := u.fetchRelease(ctx, targetVersion)
	if err != nil {
		return err
	}

	tagNorm := normalizeVersion(rel.TagName)
	if tagNorm == "" {
		return fmt.Errorf("release response missing tag_name")
	}
	curNorm := normalizeVersion(u.currentVersion)
	upToDate := curNorm == tagNorm
	if !upToDate && targetVersion == "" {
		if curVer, ok := parseSemver(curNorm); ok {
			if tagVer, ok := parseSemver(tagNorm); ok && compareSemver(curVer, tagVer) >= 0 {
				upToDate = true
			}
		}
	}

	if upToDate && (targetVersion == "" || checkOnly) {
		_, err := fmt.Fprintf(out, "ccdeck is already up to date (%s)\n", displayVersion(u.currentVersion))
		return err
	}

	curDisp := displayVersion(u.currentVersion)
	tagDisp := displayVersion(rel.TagName)

	if checkOnly {
		_, err := fmt.Fprintf(out, "update available: %s -> %s\n", curDisp, tagDisp)
		return err
	}

	assetName := fmt.Sprintf("ccdeck_%s_%s_%s.tar.gz", tagNorm, u.goos, u.goarch)
	archiveAsset, ok := findAsset(rel.Assets, assetName)
	if !ok {
		return fmt.Errorf("release %s does not provide asset %q for %s/%s", tagDisp, assetName, u.goos, u.goarch)
	}
	checksumAsset, ok := findAsset(rel.Assets, "checksums.txt")
	if !ok {
		return fmt.Errorf("release %s does not provide checksums.txt", tagDisp)
	}

	checksumsData, err := u.downloadBounded(ctx, checksumAsset.BrowserDownloadURL, maxMetadataBytes, "checksums.txt")
	if err != nil {
		return err
	}
	expectedSum, err := lookupChecksum(checksumsData, assetName)
	if err != nil {
		return err
	}

	archiveData, err := u.downloadBounded(ctx, archiveAsset.BrowserDownloadURL, maxArchiveBytes, assetName)
	if err != nil {
		return err
	}

	actualHash := sha256.Sum256(archiveData)
	actualSum := hex.EncodeToString(actualHash[:])
	if actualSum != expectedSum {
		return fmt.Errorf("checksum mismatch for %s: got %s, want %s", assetName, actualSum, expectedSum)
	}

	binData, err := extractBinary(archiveData)
	if err != nil {
		return err
	}

	targetPath, err := u.resolveTarget()
	if err != nil {
		return err
	}
	if err := writeExecutableAtomically(targetPath, binData); err != nil {
		return err
	}

	_, err = fmt.Fprintf(out, "updated ccdeck: %s -> %s (%s)\n", curDisp, tagDisp, targetPath)
	return err
}

func (u *updater) fetchRelease(ctx context.Context, targetVersion string) (githubRelease, error) {
	base := strings.TrimRight(u.apiBase, "/")
	endpoint := base + "/latest"
	if targetVersion != "" {
		norm := normalizeVersion(targetVersion)
		if norm == "" || strings.ContainsAny(norm, "/?#\\ \t\r\n") || strings.Contains(norm, "..") {
			return githubRelease{}, fmt.Errorf("invalid version %q", targetVersion)
		}
		endpoint = base + "/tags/" + url.PathEscape("v"+norm)
	}

	body, err := u.downloadBounded(ctx, endpoint, maxMetadataBytes, "release metadata")
	if err != nil {
		return githubRelease{}, err
	}
	var rel githubRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return githubRelease{}, fmt.Errorf("decode release metadata: %w", err)
	}
	return rel, nil
}

func (u *updater) downloadBounded(ctx context.Context, rawURL string, maxBytes int64, label string) ([]byte, error) {
	if rawURL == "" {
		return nil, fmt.Errorf("%s URL is empty", label)
	}
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse %s URL: %w", label, err)
	}
	if parsedURL.Scheme != "https" {
		return nil, fmt.Errorf("refusing non-HTTPS URL scheme %q for %s", parsedURL.Scheme, label)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build request for %s: %w", label, err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ccdeck/"+u.currentVersion)

	resp, err := u.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", label, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s: unexpected HTTP status %s", label, resp.Status)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", label, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%s exceeds maximum allowed size (%d bytes)", label, maxBytes)
	}
	return data, nil
}

func (u *updater) resolveTarget() (string, error) {
	rawPath, err := u.execPath()
	if err != nil {
		return "", fmt.Errorf("locate current executable: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(rawPath)
	if err != nil {
		return "", fmt.Errorf("resolve executable path %q: %w", rawPath, err)
	}
	return resolved, nil
}

func normalizeVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

type semver struct {
	major   int
	minor   int
	patch   int
	commits int
	pre     string
}

func parseSemver(v string) (semver, bool) {
	s := normalizeVersion(v)
	if s == "" {
		return semver{}, false
	}
	s, _, _ = strings.Cut(s, "+")
	core, pre, hasPre := strings.Cut(s, "-")
	if hasPre && pre == "" {
		return semver{}, false
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	var nums [3]int
	for i, p := range parts {
		n, ok := parseDigits(p)
		if !ok {
			return semver{}, false
		}
		nums[i] = n
	}
	commits := 0
	if n, ok := parseGitDescribeAhead(pre); ok {
		commits = n
		pre = ""
	}
	return semver{major: nums[0], minor: nums[1], patch: nums[2], commits: commits, pre: pre}, true
}

func parseGitDescribeAhead(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	s = strings.TrimSuffix(s, "-dirty")
	countStr, hash, ok := strings.Cut(s, "-g")
	if !ok || len(hash) < 4 {
		return 0, false
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return 0, false
		}
	}
	n, ok := parseDigits(countStr)
	if !ok || n <= 0 {
		return 0, false
	}
	return n, true
}

func parseDigits(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

func compareSemver(a, b semver) int {
	if c := cmp.Compare(a.major, b.major); c != 0 {
		return c
	}
	if c := cmp.Compare(a.minor, b.minor); c != 0 {
		return c
	}
	if c := cmp.Compare(a.patch, b.patch); c != 0 {
		return c
	}
	switch {
	case a.pre == b.pre:
		return cmp.Compare(a.commits, b.commits)
	case a.pre == "":
		return 1
	case b.pre == "":
		return -1
	}
	ap := strings.Split(a.pre, ".")
	bp := strings.Split(b.pre, ".")
	for i := 0; i < len(ap) && i < len(bp); i++ {
		if ap[i] == bp[i] {
			continue
		}
		an, aNum := parseDigits(ap[i])
		bn, bNum := parseDigits(bp[i])
		switch {
		case aNum && bNum:
			return cmp.Compare(an, bn)
		case aNum:
			return -1
		case bNum:
			return 1
		default:
			return cmp.Compare(ap[i], bp[i])
		}
	}
	return cmp.Compare(len(ap), len(bp))
}

func displayVersion(v string) string {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" || trimmed == "dev" {
		return "dev"
	}
	return "v" + strings.TrimPrefix(trimmed, "v")
}

func findAsset(assets []releaseAsset, name string) (releaseAsset, bool) {
	for _, a := range assets {
		if a.Name == name {
			return a, true
		}
	}
	return releaseAsset{}, false
}

func lookupChecksum(checksums []byte, assetName string) (string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(checksums))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		fileField := strings.TrimPrefix(fields[1], "*")
		fileField = strings.TrimPrefix(fileField, "./")
		if fileField != assetName {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 {
			return "", fmt.Errorf("invalid sha256 checksum length for %s", assetName)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return "", fmt.Errorf("invalid sha256 checksum hex for %s: %w", assetName, err)
		}
		return sum, nil
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("scan checksums.txt: %w", err)
	}
	return "", fmt.Errorf("checksum entry for %s not found in checksums.txt", assetName)
}

func extractBinary(archiveData []byte) ([]byte, error) {
	gzr, err := gzip.NewReader(bytes.NewReader(archiveData))
	if err != nil {
		return nil, fmt.Errorf("open gzip archive: %w", err)
	}
	defer func() { _ = gzr.Close() }()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar archive: %w", err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if path.Base(hdr.Name) != "ccdeck" {
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA { //nolint:staticcheck // accept legacy '\x00' regular-file typeflag
			return nil, fmt.Errorf("archive entry %q is not a regular file", hdr.Name)
		}
		if !hdr.FileInfo().Mode().IsRegular() {
			return nil, fmt.Errorf("archive entry %q is not a regular file", hdr.Name)
		}
		if hdr.Size > maxArchiveBytes {
			return nil, fmt.Errorf("binary entry %q exceeds maximum allowed size (%d bytes)", hdr.Name, maxArchiveBytes)
		}
		bin, err := io.ReadAll(io.LimitReader(tr, maxArchiveBytes+1))
		if err != nil {
			return nil, fmt.Errorf("extract %q: %w", hdr.Name, err)
		}
		if int64(len(bin)) > maxArchiveBytes {
			return nil, fmt.Errorf("extracted binary %q exceeds maximum allowed size (%d bytes)", hdr.Name, maxArchiveBytes)
		}
		if len(bin) == 0 {
			return nil, fmt.Errorf("archive entry %q is empty", hdr.Name)
		}
		return bin, nil
	}
	return nil, errors.New("archive does not contain ccdeck binary")
}

func writeExecutableAtomically(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	tmpFile, err := os.CreateTemp(dir, ".ccdeck-update-*")
	if err != nil {
		return wrapPermissionError(targetPath, fmt.Errorf("create temp file in %s: %w", dir, err))
	}
	tmpPath := tmpFile.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return wrapPermissionError(targetPath, fmt.Errorf("write temp binary %s: %w", tmpPath, err))
	}
	if err := tmpFile.Chmod(0o755); err != nil {
		_ = tmpFile.Close()
		return wrapPermissionError(targetPath, fmt.Errorf("chmod temp binary %s: %w", tmpPath, err))
	}
	if err := tmpFile.Close(); err != nil {
		return wrapPermissionError(targetPath, fmt.Errorf("close temp binary %s: %w", tmpPath, err))
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return wrapPermissionError(targetPath, fmt.Errorf("replace %s: %w", targetPath, err))
	}
	renamed = true
	return nil
}

func wrapPermissionError(targetPath string, err error) error {
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("permission denied writing %s; try sudo ccdeck update or reinstall into ~/.local/bin: %w", targetPath, err)
	}
	return err
}
