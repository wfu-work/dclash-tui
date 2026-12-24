package mihomo

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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
)

var versionTokenRe = regexp.MustCompile(`v\d+\.\d+\.\d+(?:-[0-9A-Za-z._-]+)?`)

// KernelManager manages installed Mihomo binaries, atomic symlink switching, rollback, and capabilities.
type KernelManager struct {
	dir    string
	runner execx.Runner
}

// NewKernelManager constructs a kernel manager rooted at /var/lib/dclash/kernels.
func NewKernelManager(kernelsDir string, runner execx.Runner) *KernelManager {
	return &KernelManager{dir: kernelsDir, runner: runner}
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
		out = append(out, ipc.KernelInfo{
			Version:   ver,
			Path:      full,
			Active:    curResolved != "" && full == curResolved,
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

// DownloadRelease fetches a Mihomo Linux release from GitHub (or mirror prefix) and imports it.
func (km *KernelManager) DownloadRelease(ctx context.Context, version, mirrorURL, arch string) (ipc.KernelInfo, error) {
	if arch == "" {
		arch = runtime.GOARCH
	}
	if mirrorURL != "" && !strings.HasSuffix(mirrorURL, "/") {
		mirrorURL += "/"
	}
	client := &http.Client{Timeout: 60 * time.Second}

	if version == "" || version == "latest" {
		apiURL := "https://api.github.com/repos/MetaCubeX/mihomo/releases/latest"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
		if err != nil {
			return ipc.KernelInfo{}, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return ipc.KernelInfo{}, fmt.Errorf("query latest mihomo release: %w", err)
		}
		defer resp.Body.Close()
		var rel struct {
			TagName string `json:"tag_name"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil || rel.TagName == "" {
			return ipc.KernelInfo{}, fmt.Errorf("unable to resolve latest mihomo tag")
		}
		version = rel.TagName
	}

	assetName := fmt.Sprintf("mihomo-linux-%s-%s.gz", arch, version)
	if arch == "amd64" {
		// compatible builds work cleanly on older CentOS 7 x86_64 CPUs lacking AVX2/v3.
		assetName = fmt.Sprintf("mihomo-linux-amd64-compatible-%s.gz", version)
	}
	dlURL := fmt.Sprintf("%shttps://github.com/MetaCubeX/mihomo/releases/download/%s/%s", mirrorURL, version, assetName)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return ipc.KernelInfo{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return ipc.KernelInfo{}, fmt.Errorf("download %s: %w", dlURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ipc.KernelInfo{}, fmt.Errorf("download %s: HTTP %d", dlURL, resp.StatusCode)
	}

	tmpGz, err := os.CreateTemp("", "dclash-dl-*.gz")
	if err != nil {
		return ipc.KernelInfo{}, err
	}
	tmpGzPath := tmpGz.Name()
	defer os.Remove(tmpGzPath)

	written, err := io.Copy(tmpGz, io.LimitReader(resp.Body, maxKernelBytes+1))
	if err != nil {
		_ = tmpGz.Close()
		return ipc.KernelInfo{}, err
	}
	if written > maxKernelBytes {
		_ = tmpGz.Close()
		return ipc.KernelInfo{}, fmt.Errorf("downloaded kernel exceeds size limit (%d MiB)", maxKernelBytes>>20)
	}
	_ = tmpGz.Close()

	return km.ImportFile(ctx, tmpGzPath, version)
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
