package mihomo

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"dclash-tui/internal/sysproxy/execx"
	"dclash-tui/pkg/ipc"
)

const (
	currentSymlink = "current"
	prevSymlink    = "previous"
	maxKernelBytes = 128 << 20 // 128 MiB

	defaultGitHubAPIURL     = "https://api.github.com"
	defaultGitHubReleaseURL = "https://github.com"
)

var (
	versionTokenRe  = regexp.MustCompile(`v\d+\.\d+\.\d+(?:-[0-9A-Za-z._-]+)?`)
	fallbackMirrors = []string{
		"https://gh-proxy.org/",
		"https://ghfast.top/",
	}
)

// DownloadOptions configures online Mihomo kernel downloads.
type DownloadOptions struct {
	Version   string
	MirrorURL string
	Arch      string
	ProxyPort int
}

// KernelManager manages installed Mihomo binaries, atomic symlink switching, rollback, and capabilities.
type KernelManager struct {
	dir            string
	runner         execx.Runner
	apiBaseURL     string
	releaseBaseURL string
	customEndpoint bool
}

// NewKernelManager constructs a kernel manager rooted at /var/lib/dclash/kernels.
func NewKernelManager(kernelsDir string, runner execx.Runner) *KernelManager {
	return &KernelManager{
		dir:            kernelsDir,
		runner:         runner,
		apiBaseURL:     defaultGitHubAPIURL,
		releaseBaseURL: defaultGitHubReleaseURL,
	}
}

// SetEndpoints overrides GitHub API / Release base URLs (used for self-hosted mirrors and tests).
func (km *KernelManager) SetEndpoints(apiBase, releaseBase string) {
	if apiBase != "" {
		km.apiBaseURL = strings.TrimRight(apiBase, "/")
	}
	if releaseBase != "" {
		km.releaseBaseURL = strings.TrimRight(releaseBase, "/")
	}
	km.customEndpoint = true
}

// CurrentPath resolves the active Mihomo binary symlink.
func (km *KernelManager) CurrentPath() (string, error) {
	link := filepath.Join(km.dir, currentSymlink)
	resolved, err := filepath.EvalSymlinks(link)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("kernel path %s is a directory", resolved)
	}
	return resolved, nil
}

// CurrentVersion returns the active installed version string (or "" if none active).
func (km *KernelManager) CurrentVersion() string {
	p, err := km.CurrentPath()
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(filepath.Base(p), "mihomo-")
}

// List returns all installed mihomo-<version> binaries.
func (km *KernelManager) List() ([]ipc.KernelInfo, error) {
	entries, err := os.ReadDir(km.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []ipc.KernelInfo{}, nil
		}
		return nil, err
	}
	curResolved, _ := km.CurrentPath()
	var curInfo os.FileInfo
	if curResolved != "" {
		curInfo, _ = os.Stat(curResolved)
	}
	var out []ipc.KernelInfo
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "mihomo-") || e.IsDir() {
			continue
		}
		full := filepath.Join(km.dir, name)
		info, err := os.Stat(full)
		if err != nil {
			continue
		}
		ver := strings.TrimPrefix(name, "mihomo-")
		active := curInfo != nil && os.SameFile(curInfo, info)
		out = append(out, ipc.KernelInfo{
			Version:   ver,
			Path:      full,
			Active:    active,
			SizeBytes: info.Size(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version > out[j].Version })
	return out, nil
}

// ImportFile imports a raw Mihomo binary or `.gz` archive, verifies it with `-v`,
// and installs it as mihomo-<version> without modifying `current` until Use() is called.
func (km *KernelManager) ImportFile(ctx context.Context, srcPath, versionHint string) (ipc.KernelInfo, error) {
	if err := os.MkdirAll(km.dir, 0o755); err != nil {
		return ipc.KernelInfo{}, err
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return ipc.KernelInfo{}, fmt.Errorf("open kernel file: %w", err)
	}
	defer f.Close()

	var reader io.Reader = f
	if strings.HasSuffix(strings.ToLower(srcPath), ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return ipc.KernelInfo{}, fmt.Errorf("invalid gzip kernel archive: %w", err)
		}
		defer gz.Close()
		reader = gz
	}

	tmpFile, err := os.CreateTemp(km.dir, ".mihomo-import-*")
	if err != nil {
		return ipc.KernelInfo{}, err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	written, err := io.Copy(tmpFile, io.LimitReader(reader, maxKernelBytes+1))
	if err != nil {
		_ = tmpFile.Close()
		return ipc.KernelInfo{}, fmt.Errorf("extract kernel binary: %w", err)
	}
	if written > maxKernelBytes {
		_ = tmpFile.Close()
		return ipc.KernelInfo{}, fmt.Errorf("kernel binary exceeds size limit (%d MiB)", maxKernelBytes>>20)
	}
	if written == 0 {
		_ = tmpFile.Close()
		return ipc.KernelInfo{}, errors.New("kernel file is empty")
	}
	if err := tmpFile.Chmod(0o755); err != nil {
		_ = tmpFile.Close()
		return ipc.KernelInfo{}, err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return ipc.KernelInfo{}, err
	}
	if err := tmpFile.Close(); err != nil {
		return ipc.KernelInfo{}, err
	}

	// Verify the imported file executes and reports a version (`mihomo -v`).
	verifyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(verifyCtx, tmpPath, "-v").CombinedOutput()
	if err != nil {
		return ipc.KernelInfo{}, fmt.Errorf("kernel sanity check (`-v`) failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	ver := sanitizeVersion(versionHint)
	if ver == "" {
		if m := versionTokenRe.FindString(string(out)); m != "" {
			ver = m
		} else {
			ver = fmt.Sprintf("custom-%d", time.Now().Unix())
		}
	}

	finalPath := filepath.Join(km.dir, "mihomo-"+ver)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return ipc.KernelInfo{}, err
	}
	cleanup = false

	return ipc.KernelInfo{
		Version:   ver,
		Path:      finalPath,
		SizeBytes: written,
	}, nil
}

// Use atomically flips `current` symlink to mihomo-<version> and records `previous` for Rollback.
func (km *KernelManager) Use(version string) error {
	ver := sanitizeVersion(version)
	if ver == "" {
		return fmt.Errorf("invalid kernel version %q", version)
	}
	target := filepath.Join(km.dir, "mihomo-"+ver)
	if _, err := os.Stat(target); err != nil {
		return fmt.Errorf("kernel version %s not installed: %w", ver, err)
	}

	if oldTarget, err := km.CurrentPath(); err == nil && oldTarget != target {
		_ = atomicSymlink(oldTarget, filepath.Join(km.dir, prevSymlink))
	}
	return atomicSymlink(target, filepath.Join(km.dir, currentSymlink))
}

// Rollback switches `current` back to `previous` and returns the restored version name.
func (km *KernelManager) Rollback() (string, error) {
	prevLink := filepath.Join(km.dir, prevSymlink)
	prevTarget, err := filepath.EvalSymlinks(prevLink)
	if err != nil {
		return "", fmt.Errorf("no previous kernel version available for rollback: %w", err)
	}
	curTarget, _ := km.CurrentPath()
	if err := atomicSymlink(prevTarget, filepath.Join(km.dir, currentSymlink)); err != nil {
		return "", err
	}
	if curTarget != "" && curTarget != prevTarget {
		_ = atomicSymlink(curTarget, prevLink)
	}
	return strings.TrimPrefix(filepath.Base(prevTarget), "mihomo-"), nil
}

// Remove deletes an inactive installed kernel binary. Refuses deleting the active kernel.
func (km *KernelManager) Remove(version string) error {
	ver := sanitizeVersion(version)
	if ver == "" {
		return fmt.Errorf("invalid kernel version %q", version)
	}
	target := filepath.Join(km.dir, "mihomo-"+ver)
	targetInfo, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("remove kernel %s: %w", ver, err)
	}
	if cur, err := km.CurrentPath(); err == nil {
		if curInfo, cerr := os.Stat(cur); cerr == nil && os.SameFile(curInfo, targetInfo) {
			return fmt.Errorf("cannot remove currently active kernel %s; switch version first", ver)
		}
	}
	if err := os.Remove(target); err != nil {
		return fmt.Errorf("remove kernel %s: %w", ver, err)
	}
	if prev, err := filepath.EvalSymlinks(filepath.Join(km.dir, prevSymlink)); err == nil {
		if prevInfo, perr := os.Stat(prev); perr == nil && os.SameFile(prevInfo, targetInfo) {
			_ = os.Remove(filepath.Join(km.dir, prevSymlink))
		}
	}
	return nil
}

// EnsureCapabilities applies or clears Linux file capabilities (setcap) on the active Mihomo binary.
// Required on CentOS 7 kernel 3.10 for optional tproxy/tun modes because AmbientCapabilities is unsupported.
func (km *KernelManager) EnsureCapabilities(ctx context.Context, needNetAdmin bool) error {
	binPath, err := km.CurrentPath()
	if err != nil {
		return err
	}
	if km.runner == nil {
		return nil
	}
	if !needNetAdmin {
		if _, err := km.runner.LookPath("setcap"); err == nil {
			_, _ = km.runner.Run(ctx, "setcap", "-r", binPath)
		}
		return nil
	}
	if _, err := km.runner.LookPath("setcap"); err != nil {
		return fmt.Errorf("setcap not installed (install libcap package or use default redirect engine): %w", err)
	}
	if res, err := km.runner.Run(ctx, "setcap", "cap_net_admin,cap_net_raw+ep", binPath); err != nil {
		return fmt.Errorf("setcap failed on %s: %w (%s)", binPath, err, strings.TrimSpace(res.Stderr))
	}
	return nil
}

// CheckUpdate queries upstream MetaCubeX/mihomo for the latest release and compares it with CurrentVersion().
func (km *KernelManager) CheckUpdate(ctx context.Context, mirrorURL string, proxyPort int) (ipc.KernelCheckResponse, error) {
	latest, relURL, err := km.resolveLatestTag(ctx, mirrorURL, proxyPort)
	if err != nil {
		return ipc.KernelCheckResponse{}, err
	}
	cur := km.CurrentVersion()
	return ipc.KernelCheckResponse{
		CurrentVersion:  cur,
		LatestVersion:   latest,
		UpdateAvailable: cur == "" || !strings.EqualFold(cur, latest),
		ReleaseURL:      relURL,
	}, nil
}

// DownloadRelease fetches a Mihomo Linux release from GitHub (or mirror prefix) and imports it.
func (km *KernelManager) DownloadRelease(ctx context.Context, version, mirrorURL, arch string) (ipc.KernelInfo, error) {
	return km.DownloadReleaseWithOptions(ctx, DownloadOptions{
		Version:   version,
		MirrorURL: mirrorURL,
		Arch:      arch,
	})
}

// DownloadReleaseWithOptions downloads a Mihomo release with direct -> local proxy -> mirror fallback.
func (km *KernelManager) DownloadReleaseWithOptions(ctx context.Context, opts DownloadOptions) (ipc.KernelInfo, error) {
	arch := opts.Arch
	if arch == "" {
		arch = runtime.GOARCH
	}
	version := strings.TrimSpace(opts.Version)
	if version == "" || strings.EqualFold(version, "latest") {
		tag, _, err := km.resolveLatestTag(ctx, opts.MirrorURL, opts.ProxyPort)
		if err != nil {
			return ipc.KernelInfo{}, err
		}
		version = tag
	}

	assetName := mihomoAssetName(arch, version)
	rawURL := fmt.Sprintf("%s/MetaCubeX/mihomo/releases/download/%s/%s", km.releaseBaseURL, version, assetName)

	tmpGz, err := os.CreateTemp("", "dclash-dl-*.gz")
	if err != nil {
		return ipc.KernelInfo{}, err
	}
	tmpGzPath := tmpGz.Name()
	_ = tmpGz.Close()
	defer os.Remove(tmpGzPath)

	if err := km.downloadToFile(ctx, rawURL, tmpGzPath, opts.MirrorURL, opts.ProxyPort, maxKernelBytes); err != nil {
		return ipc.KernelInfo{}, err
	}
	return km.ImportFile(ctx, tmpGzPath, version)
}

func mihomoAssetName(arch, version string) string {
	switch arch {
	case "amd64":
		// compatible builds work reliably on older CentOS 7 x86_64 CPUs lacking AVX2/v3.
		return fmt.Sprintf("mihomo-linux-amd64-compatible-%s.gz", version)
	case "arm64":
		return fmt.Sprintf("mihomo-linux-arm64-%s.gz", version)
	case "386":
		return fmt.Sprintf("mihomo-linux-386-%s.gz", version)
	case "arm", "armv7":
		return fmt.Sprintf("mihomo-linux-armv7-%s.gz", version)
	default:
		return fmt.Sprintf("mihomo-linux-%s-%s.gz", arch, version)
	}
}

func (km *KernelManager) resolveLatestTag(ctx context.Context, mirrorURL string, proxyPort int) (string, string, error) {
	apiURL := km.apiBaseURL + "/repos/MetaCubeX/mihomo/releases/latest"
	redirectURL := km.releaseBaseURL + "/MetaCubeX/mihomo/releases/latest"

	clients := buildHTTPClients(proxyPort, 15*time.Second)

	// 1. Try GitHub JSON API (direct, then via local proxy if available).
	var lastErr error
	for _, client := range clients {
		tag, htmlURL, err := fetchLatestFromAPI(ctx, client, apiURL)
		if err == nil && tag != "" {
			return tag, htmlURL, nil
		}
		lastErr = err
	}

	// 2. Fallback to reading 302 redirect Location on /releases/latest (avoids 60 req/hr API rate limit
	// and works through GitHub mirror proxies on walled CentOS 7 hosts!).
	candidates := []string{redirectURL}
	if !km.customEndpoint {
		for _, m := range collectMirrors(mirrorURL) {
			candidates = append(candidates, m+redirectURL)
		}
	}
	for _, u := range candidates {
		for _, client := range clients {
			tag, err := fetchLatestFromRedirect(ctx, client, u)
			if err == nil && tag != "" {
				return tag, fmt.Sprintf("%s/MetaCubeX/mihomo/releases/tag/%s", km.releaseBaseURL, tag), nil
			}
			lastErr = err
		}
	}
	return "", "", fmt.Errorf("unable to resolve latest mihomo release (check network or pass --mirror): %v", lastErr)
}

func (km *KernelManager) downloadToFile(ctx context.Context, rawURL, dstPath, mirrorURL string, proxyPort int, maxBytes int64) error {
	var candidates []string
	if km.customEndpoint {
		candidates = []string{rawURL}
	} else if strings.TrimSpace(mirrorURL) != "" {
		candidates = append(candidates, normalizeMirrorPrefix(mirrorURL)+rawURL, rawURL)
	} else {
		candidates = append(candidates, rawURL)
		for _, m := range fallbackMirrors {
			candidates = append(candidates, m+rawURL)
		}
	}

	clients := buildHTTPClients(proxyPort, 90*time.Second)
	var lastErr error
	for _, targetURL := range candidates {
		for _, client := range clients {
			err := doDownloadFile(ctx, client, targetURL, dstPath, maxBytes)
			if err == nil {
				return nil
			}
			lastErr = err
		}
	}
	return fmt.Errorf("download %s failed across all routes: %w", rawURL, lastErr)
}

func doDownloadFile(ctx context.Context, client *http.Client, targetURL, dstPath string, maxBytes int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "dclash-tui")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, targetURL)
	}
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written == 0 {
		return fmt.Errorf("empty download body from %s", targetURL)
	}
	if written > maxBytes {
		return fmt.Errorf("downloaded file exceeds size limit (%d MiB)", maxBytes>>20)
	}
	return nil
}

func fetchLatestFromAPI(ctx context.Context, client *http.Client, apiURL string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "dclash-tui")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("GitHub API HTTP %d", resp.StatusCode)
	}
	var rel struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return "", "", err
	}
	if sanitizeVersion(rel.TagName) == "" {
		return "", "", errors.New("empty tag_name in GitHub API response")
	}
	return strings.TrimSpace(rel.TagName), rel.HTMLURL, nil
}

func fetchLatestFromRedirect(ctx context.Context, baseClient *http.Client, targetURL string) (string, error) {
	noRedir := *baseClient
	noRedir.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, targetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "dclash-tui")
	resp, err := noRedir.Do(req)
	if err != nil {
		return "", err
	}
	_ = resp.Body.Close()
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("no redirect Location from %s (HTTP %d)", targetURL, resp.StatusCode)
	}
	if m := versionTokenRe.FindString(loc); m != "" {
		return m, nil
	}
	return "", fmt.Errorf("no version tag found in redirect Location %q", loc)
}

func buildHTTPClients(proxyPort int, timeout time.Duration) []*http.Client {
	direct := &http.Client{
		Timeout:   timeout,
		Transport: &http.Transport{TLSHandshakeTimeout: 10 * time.Second},
	}
	clients := []*http.Client{direct}
	if proxyPort > 0 {
		if pu, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort)); err == nil {
			clients = append(clients, &http.Client{
				Timeout: timeout,
				Transport: &http.Transport{
					Proxy:               http.ProxyURL(pu),
					TLSHandshakeTimeout: 10 * time.Second,
				},
			})
		}
	}
	return clients
}

func collectMirrors(userMirror string) []string {
	var out []string
	if m := normalizeMirrorPrefix(userMirror); m != "" {
		out = append(out, m)
	}
	for _, fm := range fallbackMirrors {
		if m := normalizeMirrorPrefix(fm); m != "" && !strings.EqualFold(m, normalizeMirrorPrefix(userMirror)) {
			out = append(out, m)
		}
	}
	return out
}

func normalizeMirrorPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasSuffix(s, "/") {
		s += "/"
	}
	return s
}

func atomicSymlink(target, linkPath string) error {
	dir := filepath.Dir(linkPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpLink := fmt.Sprintf("%s.tmp-%d", linkPath, time.Now().UnixNano())
	_ = os.Remove(tmpLink)
	if err := os.Symlink(target, tmpLink); err != nil {
		return err
	}
	if err := os.Rename(tmpLink, linkPath); err != nil {
		_ = os.Remove(tmpLink)
		return err
	}
	return nil
}

func sanitizeVersion(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "/\\ \t\n\r") || strings.Contains(s, "..") {
		return ""
	}
	return s
}
