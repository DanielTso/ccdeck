package cmd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type tarEntry struct {
	name     string
	typeflag byte
	body     string
	linkname string
}

func buildTestArchive(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: e.typeflag,
			Mode:     0o755,
			Size:     int64(len(e.body)),
			Linkname: e.linkname,
		}
		if e.typeflag == tar.TypeDir {
			hdr.Mode = 0o755
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %s: %v", e.name, err)
		}
		if e.typeflag == tar.TypeReg && len(e.body) > 0 {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatalf("write tar body %s: %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func tlsClient(srv *httptest.Server) *http.Client {
	c := srv.Client()
	c.CheckRedirect = httpsCheckRedirect
	return c
}

func TestUpdaterCheck(t *testing.T) {
	var sawHeaders http.Header
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/latest" {
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
		sawHeaders = r.Header.Clone()
		_ = json.NewEncoder(w).Encode(githubRelease{TagName: "v0.2.0"})
	}))
	defer srv.Close()

	t.Run("newer version available", func(t *testing.T) {
		u := &updater{
			apiBase:        srv.URL,
			client:         tlsClient(srv),
			currentVersion: "0.1.0",
			goos:           "linux",
			goarch:         "amd64",
			execPath:       func() (string, error) { return "/nonexistent", nil },
		}
		var out bytes.Buffer
		if err := u.run(context.Background(), &out, true, ""); err != nil {
			t.Fatalf("run failed: %v", err)
		}
		if got, want := out.String(), "update available: v0.1.0 -> v0.2.0\n"; got != want {
			t.Errorf("output = %q, want %q", got, want)
		}
		if got := sawHeaders.Get("Accept"); got != "application/vnd.github+json" {
			t.Errorf("Accept = %q, want application/vnd.github+json", got)
		}
		if got := sawHeaders.Get("User-Agent"); got != "ccdeck/0.1.0" {
			t.Errorf("User-Agent = %q, want ccdeck/0.1.0", got)
		}
	})

	t.Run("already up to date", func(t *testing.T) {
		u := &updater{
			apiBase:        srv.URL,
			client:         tlsClient(srv),
			currentVersion: "v0.2.0",
			goos:           "linux",
			goarch:         "amd64",
			execPath:       func() (string, error) { return "/nonexistent", nil },
		}
		var out bytes.Buffer
		if err := u.run(context.Background(), &out, true, ""); err != nil {
			t.Fatalf("run failed: %v", err)
		}
		if got, want := out.String(), "ccdeck is already up to date (v0.2.0)\n"; got != want {
			t.Errorf("output = %q, want %q", got, want)
		}
	})

	t.Run("already up to date without check flag", func(t *testing.T) {
		u := &updater{
			apiBase:        srv.URL,
			client:         tlsClient(srv),
			currentVersion: "0.2.0",
			goos:           "linux",
			goarch:         "amd64",
			execPath:       func() (string, error) { return "/nonexistent", nil },
		}
		var out bytes.Buffer
		if err := u.run(context.Background(), &out, false, ""); err != nil {
			t.Fatalf("run failed: %v", err)
		}
		if got, want := out.String(), "ccdeck is already up to date (v0.2.0)\n"; got != want {
			t.Errorf("output = %q, want %q", got, want)
		}
	})
}

func TestUpdaterFullUpdateAndSymlink(t *testing.T) {
	newBin := "#!/bin/sh\necho ccdeck v0.2.0\n"
	archive := buildTestArchive(t, []tarEntry{
		{name: "README.md", typeflag: tar.TypeReg, body: "readme"},
		{name: "ccdeck", typeflag: tar.TypeReg, body: newBin},
	})
	assetName := "ccdeck_0.2.0_linux_amd64.tar.gz"
	checksums := fmt.Sprintf("%s  %s\n%s  ccdeck_0.2.0_darwin_arm64.tar.gz\n",
		sha256Hex(archive), assetName, strings.Repeat("0", 64))

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.2.0",
				Assets: []releaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/download/" + assetName},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/download/checksums.txt"},
				},
			})
		case "/download/" + assetName:
			_, _ = w.Write(archive)
		case "/download/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	realBin := filepath.Join(dir, "ccdeck-real")
	if err := os.WriteFile(realBin, []byte("old-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	symBin := filepath.Join(dir, "ccdeck")
	if err := os.Symlink(realBin, symBin); err != nil {
		t.Fatal(err)
	}

	u := &updater{
		apiBase:        srv.URL,
		client:         tlsClient(srv),
		currentVersion: "0.1.0",
		goos:           "linux",
		goarch:         "amd64",
		execPath:       func() (string, error) { return symBin, nil },
	}
	var out bytes.Buffer
	if err := u.run(context.Background(), &out, false, ""); err != nil {
		t.Fatalf("update failed: %v", err)
	}

	wantPath, err := filepath.EvalSymlinks(realBin)
	if err != nil {
		t.Fatal(err)
	}
	wantOut := fmt.Sprintf("updated ccdeck: v0.1.0 -> v0.2.0 (%s)\n", wantPath)
	if out.String() != wantOut {
		t.Errorf("output = %q, want %q", out.String(), wantOut)
	}

	gotBytes, err := os.ReadFile(realBin)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotBytes) != newBin {
		t.Errorf("binary content = %q, want %q", string(gotBytes), newBin)
	}
	info, err := os.Stat(realBin)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o755 {
		t.Errorf("binary permissions = %#o, want 0755", perm)
	}

	// Ensure no leftover temp files remain in dir.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("expected 2 entries in %s, got %d", dir, len(entries))
	}
}

func TestUpdaterSpecificVersion(t *testing.T) {
	newBin := "binary-v0.2.0"
	archive := buildTestArchive(t, []tarEntry{
		{name: "ccdeck_0.2.0/ccdeck", typeflag: tar.TypeReg, body: newBin},
	})
	assetName := "ccdeck_0.2.0_darwin_arm64.tar.gz"
	checksums := fmt.Sprintf("%s  %s\n", sha256Hex(archive), assetName)

	var requestedPaths []string
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPaths = append(requestedPaths, r.URL.Path)
		switch r.URL.Path {
		case "/tags/v0.2.0":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.2.0",
				Assets: []releaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/dl/" + assetName},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt"},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(archive)
		case "/dl/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	for _, flagVer := range []string{"v0.2.0", "0.2.0"} {
		t.Run("flag_"+flagVer, func(t *testing.T) {
			requestedPaths = nil
			target := filepath.Join(t.TempDir(), "ccdeck")
			if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
				t.Fatal(err)
			}
			u := &updater{
				apiBase:        srv.URL,
				client:         tlsClient(srv),
				currentVersion: "0.3.0",
				goos:           "darwin",
				goarch:         "arm64",
				execPath:       func() (string, error) { return target, nil },
			}
			var out bytes.Buffer
			if err := u.run(context.Background(), &out, false, flagVer); err != nil {
				t.Fatalf("update --version %s failed: %v", flagVer, err)
			}
			if len(requestedPaths) == 0 || requestedPaths[0] != "/tags/v0.2.0" {
				t.Errorf("first path = %v, want /tags/v0.2.0", requestedPaths)
			}
			got, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != newBin {
				t.Errorf("binary = %q, want %q", string(got), newBin)
			}
		})
	}
}

func TestUpdaterChecksumMismatchLeavesBinaryUntouched(t *testing.T) {
	// Serve non-gzip bytes to also prove checksum is checked BEFORE extraction.
	corruptArchive := []byte("not-even-a-gzip-stream")
	assetName := "ccdeck_0.2.0_linux_amd64.tar.gz"
	wrongSum := strings.Repeat("a", 64)

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.2.0",
				Assets: []releaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/dl/" + assetName},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt"},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(corruptArchive)
		case "/dl/checksums.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", wrongSum, assetName)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	target := filepath.Join(t.TempDir(), "ccdeck")
	const original = "original-binary-contents"
	if err := os.WriteFile(target, []byte(original), 0o755); err != nil {
		t.Fatal(err)
	}

	u := &updater{
		apiBase:        srv.URL,
		client:         tlsClient(srv),
		currentVersion: "0.1.0",
		goos:           "linux",
		goarch:         "amd64",
		execPath:       func() (string, error) { return target, nil },
	}
	var out bytes.Buffer
	err := u.run(context.Background(), &out, false, "")
	if err == nil {
		t.Fatal("expected checksum mismatch error, got nil")
	}
	if !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("error = %q, want checksum mismatch", err.Error())
	}

	got, readErr := os.ReadFile(target)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != original {
		t.Errorf("existing binary modified: got %q, want %q", string(got), original)
	}
}

func TestUpdaterMissingPlatformAsset(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(githubRelease{
			TagName: "v0.2.0",
			Assets: []releaseAsset{
				{Name: "ccdeck_0.2.0_darwin_arm64.tar.gz", BrowserDownloadURL: "https://example.invalid/asset"},
				{Name: "checksums.txt", BrowserDownloadURL: "https://example.invalid/checksums"},
			},
		})
	}))
	defer srv.Close()

	target := filepath.Join(t.TempDir(), "ccdeck")
	const original = "untouched"
	if err := os.WriteFile(target, []byte(original), 0o755); err != nil {
		t.Fatal(err)
	}

	u := &updater{
		apiBase:        srv.URL,
		client:         tlsClient(srv),
		currentVersion: "0.1.0",
		goos:           "linux",
		goarch:         "amd64",
		execPath:       func() (string, error) { return target, nil },
	}
	var out bytes.Buffer
	err := u.run(context.Background(), &out, false, "")
	if err == nil {
		t.Fatal("expected missing asset error, got nil")
	}
	if !strings.Contains(err.Error(), "ccdeck_0.2.0_linux_amd64.tar.gz") {
		t.Errorf("error = %q, want asset name in error", err.Error())
	}

	got, readErr := os.ReadFile(target)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != original {
		t.Errorf("existing binary modified: got %q, want %q", string(got), original)
	}
}

func TestExtractBinaryRejectsNonRegularAndEmpty(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		archive := buildTestArchive(t, []tarEntry{
			{name: "ccdeck", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"},
		})
		_, err := extractBinary(archive)
		if err == nil {
			t.Fatal("expected error for symlink entry named ccdeck")
		}
		if !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("error = %q, want 'not a regular file'", err.Error())
		}
	})

	t.Run("hardlink", func(t *testing.T) {
		archive := buildTestArchive(t, []tarEntry{
			{name: "other", typeflag: tar.TypeReg, body: "payload"},
			{name: "ccdeck", typeflag: tar.TypeLink, linkname: "other"},
		})
		_, err := extractBinary(archive)
		if err == nil {
			t.Fatal("expected error for hard link entry named ccdeck")
		}
		if !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("error = %q, want 'not a regular file'", err.Error())
		}
	})

	t.Run("empty binary", func(t *testing.T) {
		archive := buildTestArchive(t, []tarEntry{
			{name: "ccdeck", typeflag: tar.TypeReg, body: ""},
		})
		_, err := extractBinary(archive)
		if err == nil {
			t.Fatal("expected error for empty ccdeck entry")
		}
		if !strings.Contains(err.Error(), "empty") {
			t.Errorf("error = %q, want 'empty'", err.Error())
		}
	})
}

func TestUpdaterRejectsNonHTTPSURLAndRedirect(t *testing.T) {
	httpSrv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		t.Fatal("unexpected request to plain HTTP server")
	}))
	defer httpSrv.Close()

	t.Run("rejects http download URL", func(t *testing.T) {
		assetName := "ccdeck_0.2.0_linux_amd64.tar.gz"
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/latest" {
				_ = json.NewEncoder(w).Encode(githubRelease{
					TagName: "v0.2.0",
					Assets: []releaseAsset{
						{Name: assetName, BrowserDownloadURL: httpSrv.URL + "/" + assetName},
						{Name: "checksums.txt", BrowserDownloadURL: httpSrv.URL + "/checksums.txt"},
					},
				})
				return
			}
			http.NotFound(w, r)
		}))
		defer tlsSrv.Close()

		u := &updater{
			apiBase:        tlsSrv.URL,
			client:         tlsClient(tlsSrv),
			currentVersion: "0.1.0",
			goos:           "linux",
			goarch:         "amd64",
			execPath:       func() (string, error) { return "/nonexistent", nil },
		}
		var out bytes.Buffer
		err := u.run(context.Background(), &out, false, "")
		if err == nil {
			t.Fatal("expected error for http:// download URL")
		}
		if !strings.Contains(err.Error(), "non-HTTPS") {
			t.Errorf("error = %q, want non-HTTPS", err.Error())
		}
	})

	t.Run("rejects redirect to http", func(t *testing.T) {
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, httpSrv.URL+"/redirected", http.StatusFound)
		}))
		defer tlsSrv.Close()

		u := &updater{
			apiBase:        tlsSrv.URL,
			client:         tlsClient(tlsSrv),
			currentVersion: "0.1.0",
			goos:           "linux",
			goarch:         "amd64",
			execPath:       func() (string, error) { return "/nonexistent", nil },
		}
		var out bytes.Buffer
		err := u.run(context.Background(), &out, true, "")
		if err == nil {
			t.Fatal("expected error for redirect to http://")
		}
		if !strings.Contains(err.Error(), "non-HTTPS") {
			t.Errorf("error = %q, want non-HTTPS", err.Error())
		}
	})
}

func TestNewUpdaterDefaults(t *testing.T) {
	oldVer := version
	t.Cleanup(func() { version = oldVer })
	version = "v0.3.0"

	u := newUpdater()
	if u.currentVersion != "v0.3.0" {
		t.Errorf("currentVersion = %q, want v0.3.0", u.currentVersion)
	}
	if u.client == nil || u.client.CheckRedirect == nil {
		t.Fatal("expected CheckRedirect configured on newUpdater client")
	}
}

func TestUpdateCmdRegistered(t *testing.T) {
	root := NewRootCmd()
	cmd, _, err := root.Find([]string{"update"})
	if err != nil {
		t.Fatalf("find update subcommand: %v", err)
	}
	if cmd.Name() != "update" {
		t.Fatalf("command name = %q, want update", cmd.Name())
	}
	for _, flagName := range []string{"check", "version"} {
		if cmd.Flags().Lookup(flagName) == nil {
			t.Errorf("flag --%s not registered on update subcommand", flagName)
		}
	}
	if _, err := run(t, "update", "unexpected-arg"); err == nil {
		t.Fatal("expected error for unexpected positional argument")
	}
}

func TestUpdaterRefusesDowngradeUnlessVersionSet(t *testing.T) {
	newBin := "binary-v0.2.0"
	archive := buildTestArchive(t, []tarEntry{
		{name: "ccdeck", typeflag: tar.TypeReg, body: newBin},
	})
	assetName := "ccdeck_0.2.0_linux_amd64.tar.gz"
	checksums := fmt.Sprintf("%s  %s\n", sha256Hex(archive), assetName)

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest", "/tags/v0.2.0":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.2.0",
				Assets: []releaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/dl/" + assetName},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt"},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(archive)
		case "/dl/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	for _, tc := range []struct {
		name      string
		curVer    string
		checkOnly bool
	}{
		{"newer major.minor.patch check", "v0.3.0", true},
		{"newer major.minor.patch update", "0.3.0", false},
		{"newer prerelease", "v0.2.1-rc.1", false},
		{"same version with build metadata", "v0.2.0+dirty", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "ccdeck")
			const orig = "newer-binary"
			if err := os.WriteFile(target, []byte(orig), 0o755); err != nil {
				t.Fatal(err)
			}
			u := &updater{
				apiBase:        srv.URL,
				client:         tlsClient(srv),
				currentVersion: tc.curVer,
				goos:           "linux",
				goarch:         "amd64",
				execPath:       func() (string, error) { return target, nil },
			}
			var out bytes.Buffer
			if err := u.run(context.Background(), &out, tc.checkOnly, ""); err != nil {
				t.Fatalf("run failed: %v", err)
			}
			if !strings.Contains(out.String(), "already up to date") {
				t.Errorf("output = %q, want already up to date", out.String())
			}
			got, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != orig {
				t.Errorf("binary was overwritten: got %q, want %q", string(got), orig)
			}
		})
	}

	t.Run("prerelease upgrades to final release", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "ccdeck")
		if err := os.WriteFile(target, []byte("rc-binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		u := &updater{
			apiBase:        srv.URL,
			client:         tlsClient(srv),
			currentVersion: "v0.2.0-rc.1",
			goos:           "linux",
			goarch:         "amd64",
			execPath:       func() (string, error) { return target, nil },
		}
		var out bytes.Buffer
		if err := u.run(context.Background(), &out, false, ""); err != nil {
			t.Fatalf("run failed: %v", err)
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != newBin {
			t.Errorf("binary = %q, want %q", string(got), newBin)
		}
	})

	t.Run("explicit version allows downgrade", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "ccdeck")
		if err := os.WriteFile(target, []byte("newer-binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		u := &updater{
			apiBase:        srv.URL,
			client:         tlsClient(srv),
			currentVersion: "v0.3.0",
			goos:           "linux",
			goarch:         "amd64",
			execPath:       func() (string, error) { return target, nil },
		}
		var out bytes.Buffer
		if err := u.run(context.Background(), &out, false, "v0.2.0"); err != nil {
			t.Fatalf("run failed: %v", err)
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != newBin {
			t.Errorf("binary = %q, want %q", string(got), newBin)
		}
	})

	t.Run("git describe ahead of release does not downgrade", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "ccdeck")
		if err := os.WriteFile(target, []byte("dev-ahead-binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		u := &updater{
			apiBase:        srv.URL,
			client:         tlsClient(srv),
			currentVersion: "v0.2.0-3-gabcdef1-dirty",
			goos:           "linux",
			goarch:         "amd64",
			execPath:       func() (string, error) { return target, nil },
		}
		var out bytes.Buffer
		if err := u.run(context.Background(), &out, false, ""); err != nil {
			t.Fatalf("run failed: %v", err)
		}
		if !strings.Contains(out.String(), "already up to date") {
			t.Errorf("output = %q, want 'already up to date'", out.String())
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "dev-ahead-binary" {
			t.Errorf("binary was overwritten with %q", string(got))
		}
	})
}
