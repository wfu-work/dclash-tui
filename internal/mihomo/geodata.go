package mihomo

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dclash-tui/internal/sysproxy/execx"
	"dclash-tui/pkg/ipc"
)

const maxGeoFileBytes = 64 << 20 // 64 MiB

var allowedGeoFiles = map[string]string{
	"geoip.metadb": "geoip.metadb",
	"country.mmdb": "Country.mmdb",
	"geoip.dat":    "geoip.dat",
	"geosite.dat":  "geosite.dat",
}

// GeoDataManager manages GeoIP and GeoSite files in /var/lib/dclash/mihomo/.
type GeoDataManager struct {
	mihomoDir string
}

// NewGeoDataManager creates a GeoData manager.
func NewGeoDataManager(mihomoDir string) *GeoDataManager {
	return &GeoDataManager{mihomoDir: mihomoDir}
}

// Status checks presence and sizes of GeoIP and GeoSite files.
func (g *GeoDataManager) Status() ipc.GeoDataStatus {
	st := ipc.GeoDataStatus{
		GeoIPPath:   filepath.Join(g.mihomoDir, "geoip.metadb"),
		GeoSitePath: filepath.Join(g.mihomoDir, "geosite.dat"),
	}
	for _, cand := range []string{"geoip.metadb", "Country.mmdb", "GeoIP.dat", "geoip.dat"} {
		p := filepath.Join(g.mihomoDir, cand)
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
			st.GeoIPPresent = true
			st.GeoIPPath = p
			st.GeoIPSize = info.Size()
			break
		}
	}
	for _, cand := range []string{"geosite.dat", "GeoSite.dat"} {
		p := filepath.Join(g.mihomoDir, cand)
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
			st.GeoSitePresent = true
			st.GeoSitePath = p
			st.GeoSiteSize = info.Size()
			break
		}
	}
	return st
}

// ImportFiles copies explicit GeoIP and/or GeoSite files into mihomoDir atomically.
func (g *GeoDataManager) ImportFiles(geoipPath, geositePath string) error {
	if geoipPath == "" && geositePath == "" {
		return fmt.Errorf("at least one of geoip or geosite path must be specified")
	}
	if err := os.MkdirAll(g.mihomoDir, 0o750); err != nil {
		return err
	}
	if geoipPath != "" {
		data, err := os.ReadFile(geoipPath)
		if err != nil {
			return fmt.Errorf("read geoip %s: %w", geoipPath, err)
		}
		targetName := "geoip.metadb"
		if strings.HasSuffix(strings.ToLower(geoipPath), ".dat") {
			targetName = "geoip.dat"
		} else if strings.HasSuffix(strings.ToLower(geoipPath), ".mmdb") {
			targetName = "Country.mmdb"
		}
		dst := filepath.Join(g.mihomoDir, targetName)
		if err := execx.AtomicWriteFile(dst, data, 0o644, nil, false); err != nil {
			return err
		}
		_ = execx.ChownFile(dst, "dclash", "dclash")
	}
	if geositePath != "" {
		data, err := os.ReadFile(geositePath)
		if err != nil {
			return fmt.Errorf("read geosite %s: %w", geositePath, err)
		}
		dst := filepath.Join(g.mihomoDir, "geosite.dat")
		if err := execx.AtomicWriteFile(dst, data, 0o644, nil, false); err != nil {
			return err
		}
		_ = execx.ChownFile(dst, "dclash", "dclash")
	}
	return nil
}

// ImportBundle validates and extracts allowed GeoIP/GeoSite files from an offline .tar.gz bundle.
// Any entry containing `..` or absolute paths aborts the entire import BEFORE writing any file.
func (g *GeoDataManager) ImportBundle(tarGzPath string) error {
	f, err := os.Open(tarGzPath)
	if err != nil {
		return fmt.Errorf("open bundle %s: %w", tarGzPath, err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("invalid tar.gz bundle: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	staged := make(map[string][]byte)

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read bundle tar entry: %w", err)
		}
		clean := filepath.Clean(hdr.Name)
		if filepath.IsAbs(hdr.Name) || strings.HasPrefix(clean, "..") || strings.Contains(clean, string(os.PathSeparator)+"..") {
			return fmt.Errorf("rejected unsafe path traversal entry %q in bundle", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base := strings.ToLower(filepath.Base(clean))
		targetName, ok := allowedGeoFiles[base]
		if !ok {
			continue
		}
		if hdr.Size > maxGeoFileBytes {
			return fmt.Errorf("bundle entry %q exceeds size limit", hdr.Name)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxGeoFileBytes+1))
		if err != nil {
			return fmt.Errorf("read %q from bundle: %w", hdr.Name, err)
		}
		if len(data) > maxGeoFileBytes {
			return fmt.Errorf("bundle entry %q exceeds size limit", hdr.Name)
		}
		staged[targetName] = data
	}

	if len(staged) == 0 {
		return fmt.Errorf("bundle %s contained no recognized GeoIP/GeoSite files", tarGzPath)
	}
	if err := os.MkdirAll(g.mihomoDir, 0o750); err != nil {
		return err
	}
	for name, data := range staged {
		dst := filepath.Join(g.mihomoDir, name)
		if err := execx.AtomicWriteFile(dst, data, 0o644, nil, false); err != nil {
			return err
		}
		_ = execx.ChownFile(dst, "dclash", "dclash")
	}
	return nil
}

// Download fetches geoip.metadb and geosite.dat online (optionally via mirror prefix).
func (g *GeoDataManager) Download(ctx context.Context, mirrorURL string) error {
	if mirrorURL != "" && !strings.HasSuffix(mirrorURL, "/") {
		mirrorURL += "/"
	}
	if err := os.MkdirAll(g.mihomoDir, 0o750); err != nil {
		return err
	}
	downloads := map[string]string{
		"geoip.metadb": mirrorURL + "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geoip.metadb",
		"geosite.dat":  mirrorURL + "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geosite.dat",
	}
	client := &http.Client{Timeout: 60 * time.Second}
	for name, dlURL := range downloads {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("download %s: %w", name, err)
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxGeoFileBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if len(data) > maxGeoFileBytes {
			return fmt.Errorf("download %s: file exceeds size limit (%d MiB)", name, maxGeoFileBytes>>20)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("download %s: HTTP %d", name, resp.StatusCode)
		}
		dst := filepath.Join(g.mihomoDir, name)
		if err := execx.AtomicWriteFile(dst, data, 0o644, nil, false); err != nil {
			return err
		}
		_ = execx.ChownFile(dst, "dclash", "dclash")
	}
	return nil
}
