package tproxy

import (
	"fmt"
	"strconv"
	"strings"
)

// KernelSupportsTUNWarn returns a CentOS 7 / old-kernel caution string if kernel < 4.19.
func KernelSupportsTUNWarn(kernelRelease string) string {
	major, minor, ok := parseKernelMajorMinor(kernelRelease)
	if !ok {
		return ""
	}
	if major < 4 || (major == 4 && minor < 19) {
		return fmt.Sprintf("当前内核 %s 低于 4.19（如 CentOS 7 3.10），TUN 模式存在兼容性风险，强烈建议使用默认 redirect 引擎", strings.TrimSpace(kernelRelease))
	}
	return ""
}

func parseKernelMajorMinor(rel string) (int, int, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return 0, 0, false
	}
	// Strip suffix after '-' if any (e.g. 3.10.0-1160.el7.x86_64).
	if i := strings.IndexByte(rel, '-'); i >= 0 {
		rel = rel[:i]
	}
	parts := strings.Split(rel, ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return maj, min, true
}
