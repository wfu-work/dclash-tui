package mihomo

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dclash-tui/internal/sysproxy/execx"
)

func TestAPIClientRESTAndSecretHeader(t *testing.T) {
	const wantSecret = "super-secret-token"
	var sawMode string
	var sawSelected string
	var closedAll bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+wantSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "v1.19.1", "meta": true})
		case r.Method == http.MethodPatch && r.URL.Path == "/configs":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			sawMode, _ = body["mode"].(string)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/configs":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"proxies": map[string]any{
					"Proxy": map[string]any{"name": "Proxy", "type": "Selector", "now": "HK-1", "all": []string{"HK-1", "US-1"}},
				},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/proxies/Proxy":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			sawSelected = body["name"]
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/HK-1/delay":
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": 42})
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			_ = json.NewEncoder(w).Encode(map[string]any{"connections": []any{}})
		case r.Method == http.MethodDelete && r.URL.Path == "/connections":
			closedAll = true
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	api := NewAPIClient(srv.URL, wantSecret)
	ctx := context.Background()

	ver, err := api.Version(ctx)
	if err != nil || ver != "v1.19.1" {
		t.Fatalf("Version = %q, err=%v", ver, err)
	}
	if err := api.PatchMode(ctx, "global"); err != nil || sawMode != "global" {
		t.Fatalf("PatchMode failed: saw=%q err=%v", sawMode, err)
	}
	if err := api.ReloadConfig(ctx, "/tmp/config.yaml"); err != nil {
		t.Fatalf("ReloadConfig failed: %v", err)
	}
	proxies, err := api.GetProxies(ctx)
	if err != nil || proxies["Proxy"].Now != "HK-1" {
		t.Fatalf("GetProxies = %+v, err=%v", proxies, err)
	}
	if err := api.SelectProxy(ctx, "Proxy", "US-1"); err != nil || sawSelected != "US-1" {
		t.Fatalf("SelectProxy saw=%q err=%v", sawSelected, err)
	}
	delay, err := api.TestProxyDelay(ctx, "HK-1", "http://www.gstatic.com/generate_204", 3000)
	if err != nil || delay != 42 {
		t.Fatalf("TestProxyDelay = %d, err=%v", delay, err)
	}
	if _, err := api.GetConnections(ctx); err != nil {
		t.Fatalf("GetConnections failed: %v", err)
	}
	if err := api.CloseAllConnections(ctx); err != nil || !closedAll {
		t.Fatalf("CloseAllConnections failed: closed=%v err=%v", closedAll, err)
	}
}

func TestSupervisorLifecycleCrashCallbackAndStandby(t *testing.T) {
	dir := t.TempDir()
	// 1. Standby when no kernel is installed.
	supStandby := NewSupervisor(SupervisorOptions{
		MihomoDir: dir,
		KernelPathFn: func() (string, error) {
			return "", os.ErrNotExist
		},
	})
	if err := supStandby.Start(context.Background(), filepath.Join(dir, "config.yaml")); err != nil {
		t.Fatalf("Standby Start should not hard-error, got: %v", err)
	}
	if !supStandby.Status().Standby || supStandby.Status().Running {
		t.Fatalf("expected Standby=true Running=false, got %+v", supStandby.Status())
	}

	// 2. Real subprocess that prints a log line, stays alive briefly, then crashes so OnCrash fires.
	mockCtrl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "v1.19.0"})
	}))
	defer mockCtrl.Close()

	crashMarker := filepath.Join(dir, "crashed-once")
	fakeBin := filepath.Join(dir, "fake-mihomo.sh")
	script := "#!/bin/sh\necho 'level=info msg=\"mihomo started\"'\nif [ ! -f '" + crashMarker + "' ]; then\n  touch '" + crashMarker + "'\n  sleep 0.15\n  exit 1\nfi\nsleep 10\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake-mihomo.sh: %v", err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	_ = os.WriteFile(cfgPath, []byte("mode: rule\n"), 0o640)

	var readyCount, crashCount atomic.Int32
	sup := NewSupervisor(SupervisorOptions{
		MihomoDir:      dir,
		KernelPathFn:   func() (string, error) { return fakeBin, nil },
		APIClient:      NewAPIClient(mockCtrl.URL, ""),
		RestartBackoff: 50 * time.Millisecond,
		OnReady:        func() { readyCount.Add(1) },
		OnCrash:        func(_ error) { crashCount.Add(1) },
	})

	if err := sup.Start(context.Background(), cfgPath); err != nil {
		t.Fatalf("Supervisor Start failed: %v", err)
	}
	defer sup.Stop(context.Background())

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if crashCount.Load() >= 1 && readyCount.Load() >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if crashCount.Load() < 1 {
		t.Fatalf("expected OnCrash callback to fire at least once")
	}
	if readyCount.Load() < 1 {
		t.Fatalf("expected OnReady callback to fire at least once")
	}
	if len(sup.RecentLogs()) == 0 {
		t.Fatalf("expected captured subprocess logs in ring buffer")
	}

	if err := sup.Stop(context.Background()); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if sup.Status().Running {
		t.Fatalf("expected Running=false after Stop")
	}
}

func TestKernelImportGzipSwitchRollbackAndRejectCorrupt(t *testing.T) {
	dir := t.TempDir()
	kernelsDir := filepath.Join(dir, "kernels")
	km := NewKernelManager(kernelsDir, execx.NewRealRunner())

	// Create valid fake mihomo v1.18.0 gzipped script.
	gz1 := writeGzipFile(t, filepath.Join(dir, "mihomo-v1.18.0.gz"), []byte("#!/bin/sh\necho 'Mihomo Meta v1.18.0 linux amd64'\n"))
	info1, err := km.ImportFile(context.Background(), gz1, "")
	if err != nil {
		t.Fatalf("ImportFile v1.18.0 failed: %v", err)
	}
	if info1.Version != "v1.18.0" {
		t.Fatalf("parsed version = %q, want v1.18.0", info1.Version)
	}
	if err := km.Use("v1.18.0"); err != nil {
		t.Fatalf("Use v1.18.0 failed: %v", err)
	}

	// Import v1.19.0 and switch to it.
	gz2 := writeGzipFile(t, filepath.Join(dir, "mihomo-v1.19.0.gz"), []byte("#!/bin/sh\necho 'Mihomo Meta v1.19.0 linux amd64'\n"))
	info2, err := km.ImportFile(context.Background(), gz2, "")
	if err != nil {
		t.Fatalf("ImportFile v1.19.0 failed: %v", err)
	}
	if err := km.Use(info2.Version); err != nil {
		t.Fatalf("Use v1.19.0 failed: %v", err)
	}

	// Reject corrupt gzip without altering current symlink.
	badGz := filepath.Join(dir, "corrupt.gz")
	_ = os.WriteFile(badGz, []byte("not-valid-gzip-bytes"), 0o644)
	if _, err := km.ImportFile(context.Background(), badGz, "v9.9.9"); err == nil {
		t.Fatalf("expected corrupt .gz import to fail")
	}
	curPath, err := km.CurrentPath()
	if err != nil || !strings.Contains(curPath, "v1.19.0") {
		t.Fatalf("current symlink altered after failed import: %q (err=%v)", curPath, err)
	}

	// Rollback should revert from v1.19.0 -> v1.18.0.
	prev, err := km.Rollback()
	if err != nil || prev != "v1.18.0" {
		t.Fatalf("Rollback = %q, err=%v (want v1.18.0)", prev, err)
	}
	curAfter, _ := km.CurrentPath()
	if !strings.Contains(curAfter, "v1.18.0") {
		t.Fatalf("expected current -> v1.18.0 after rollback, got %q", curAfter)
	}
}

func TestGeoDataImportRejectsPathTraversal(t *testing.T) {
	dir := t.TempDir()
	mihomoDir := filepath.Join(dir, "mihomo")
	gm := NewGeoDataManager(mihomoDir)

	// Malicious bundle with ../ path traversal must be rejected before writing anything.
	evilBundle := writeTarGz(t, filepath.Join(dir, "evil.tar.gz"), map[string][]byte{
		"../../etc/evil": []byte("pwned"),
		"geoip.metadb":   []byte("geoip-bytes"),
	})
	if err := gm.ImportBundle(evilBundle); err == nil {
		t.Fatalf("expected path traversal bundle to be rejected")
	}
	if _, err := os.Stat(filepath.Join(mihomoDir, "geoip.metadb")); !os.IsNotExist(err) {
		t.Fatalf("evil bundle should not have written any files")
	}

	// Valid bundle with geoip.metadb and geosite.dat.
	goodBundle := writeTarGz(t, filepath.Join(dir, "good.tar.gz"), map[string][]byte{
		"bundle/geoip.metadb": []byte("valid-geoip-content"),
		"bundle/geosite.dat":  []byte("valid-geosite-content"),
	})
	if err := gm.ImportBundle(goodBundle); err != nil {
		t.Fatalf("valid ImportBundle failed: %v", err)
	}
	st := gm.Status()
	if !st.GeoIPPresent || !st.GeoSitePresent || st.GeoIPSize == 0 || st.GeoSiteSize == 0 {
		t.Fatalf("unexpected GeoDataStatus: %+v", st)
	}
}

func writeGzipFile(t *testing.T, path string, data []byte) string {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, _ = gw.Write(data)
	_ = gw.Close()
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write gz %s: %v", path, err)
	}
	return path
}

func writeTarGz(t *testing.T, path string, files map[string][]byte) string {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, content := range files {
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header %s: %v", name, err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatalf("tar write %s: %v", name, err)
		}
	}
	_ = tw.Close()
	_ = gw.Close()
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write tar.gz %s: %v", path, err)
	}
	return path
}

func TestGeoDataUsesConsistentLowercaseGeoIPDat(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "geoip.dat")
	_ = os.WriteFile(src, []byte("geoip-protobuf"), 0o644)
	mihomoDir := filepath.Join(dir, "mihomo")
	gm := NewGeoDataManager(mihomoDir)
	if err := gm.ImportFiles(src, ""); err != nil {
		t.Fatalf("ImportFiles geoip.dat failed: %v", err)
	}
	entries, err := os.ReadDir(mihomoDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	foundExact := false
	for _, e := range entries {
		if e.Name() == "geoip.dat" {
			foundExact = true
		}
	}
	if !foundExact {
		t.Fatalf("expected exact lowercase 'geoip.dat' on disk (Linux case-sensitive), entries=%v", entries)
	}
}

func TestKernelLatestCheckDownloadAndRemove(t *testing.T) {
	dir := t.TempDir()
	kernelsDir := filepath.Join(dir, "kernels")

	// Prepare gzipped fake mihomo v1.20.0 script served by local httptest release server.
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write([]byte("#!/bin/sh\necho 'Mihomo Meta v1.20.0 linux amd64'\n"))
	_ = gw.Close()
	assetBytes := gzBuf.Bytes()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/MetaCubeX/mihomo/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.20.0",
				"html_url": "https://github.com/MetaCubeX/mihomo/releases/tag/v1.20.0",
			})
		case strings.HasPrefix(r.URL.Path, "/MetaCubeX/mihomo/releases/download/v1.20.0/"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(assetBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	km := NewKernelManager(kernelsDir, execx.NewRealRunner())
	km.SetEndpoints(srv.URL, srv.URL)

	// Install older v1.19.0 first.
	oldGz := writeGzipFile(t, filepath.Join(dir, "old.gz"), []byte("#!/bin/sh\necho 'Mihomo Meta v1.19.0'\n"))
	if _, err := km.ImportFile(context.Background(), oldGz, "v1.19.0"); err != nil {
		t.Fatalf("ImportFile v1.19.0: %v", err)
	}
	if err := km.Use("v1.19.0"); err != nil {
		t.Fatalf("Use v1.19.0: %v", err)
	}

	// Check latest release -> should detect update available v1.19.0 -> v1.20.0.
	chk, err := km.CheckUpdate(context.Background(), "", 0)
	if err != nil {
		t.Fatalf("CheckUpdate failed: %v", err)
	}
	if chk.CurrentVersion != "v1.19.0" || chk.LatestVersion != "v1.20.0" || !chk.UpdateAvailable {
		t.Fatalf("unexpected CheckUpdate result: %+v", chk)
	}

	// Download v1.20.0 and switch to it.
	info, err := km.DownloadReleaseWithOptions(context.Background(), DownloadOptions{
		Version: "latest",
		Arch:    "amd64",
	})
	if err != nil {
		t.Fatalf("DownloadReleaseWithOptions failed: %v", err)
	}
	if info.Version != "v1.20.0" {
		t.Fatalf("downloaded version = %q, want v1.20.0", info.Version)
	}
	if err := km.Use(info.Version); err != nil {
		t.Fatalf("Use v1.20.0: %v", err)
	}

	// Refuses deleting currently active version v1.20.0, succeeds deleting inactive v1.19.0.
	if err := km.Remove("v1.20.0"); err == nil {
		t.Fatalf("expected error refusing to remove active kernel version")
	}
	if err := km.Remove("v1.19.0"); err != nil {
		t.Fatalf("Remove inactive v1.19.0 failed: %v", err)
	}
	list, _ := km.List()
	if len(list) != 1 || list[0].Version != "v1.20.0" {
		t.Fatalf("unexpected kernel list after remove: %+v", list)
	}
}

func TestSupervisorStopDoesNotHangDuringStart(t *testing.T) {
	dir := t.TempDir()
	fakeBin := filepath.Join(dir, "slow-mihomo.sh")
	_ = os.WriteFile(fakeBin, []byte("#!/bin/sh\nsleep 30\n"), 0o755)
	cfgPath := filepath.Join(dir, "config.yaml")
	_ = os.WriteFile(cfgPath, []byte("mode: rule\n"), 0o640)

	sup := NewSupervisor(SupervisorOptions{
		MihomoDir:    dir,
		KernelPathFn: func() (string, error) { return fakeBin, nil },
	})
	if err := sup.Start(context.Background(), cfgPath); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Stop immediately before cmd.Start() may have completed inside superviseLoop.
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- sup.Stop(stopCtx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Stop returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("Stop hung when called concurrently with Start")
	}
}
