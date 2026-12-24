package profile

import (
	"strconv"
	"strings"

	"dclash-tui/internal/config"
)

// ParseUserinfo parses the Subscription-Userinfo header returned by VPNSH and standard Clash panels.
// Format: "upload=123; download=456; total=789; expire=1798761600".
func ParseUserinfo(header string) *config.Userinfo {
	h := strings.TrimSpace(header)
	if h == "" {
		return nil
	}
	var info config.Userinfo
	matched := false
	for _, part := range strings.Split(h, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			// Some panels emit float bytes (e.g. scientific notation or decimals).
			if f, ferr := strconv.ParseFloat(v, 64); ferr == nil {
				n = int64(f)
			} else {
				continue
			}
		}
		switch k {
		case "upload":
			info.Upload = n
			matched = true
		case "download":
			info.Download = n
			matched = true
		case "total":
			info.Total = n
			matched = true
		case "expire":
			info.Expire = n
			matched = true
		}
	}
	if !matched {
		return nil
	}
	return &info
}
