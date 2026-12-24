package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"dclash-tui/pkg/ipc"
)

type ctxKeyPeerUID struct{}

func withPeerUID(ctx context.Context, uid int) context.Context {
	return context.WithValue(ctx, ctxKeyPeerUID{}, uid)
}

func peerUIDFromContext(ctx context.Context) int {
	if v, ok := ctx.Value(ctxKeyPeerUID{}).(int); ok {
		return v
	}
	return -1
}

func roleForUID(uid int) ipc.Role {
	if uid == 0 {
		return ipc.RoleAdmin
	}
	return ipc.RoleOperator
}

// requireAdmin checks peer UID == 0 and writes a structured 403 APIError if denied.
func requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	uid := peerUIDFromContext(r.Context())
	if uid == 0 {
		return true
	}
	writeAPIError(w, http.StatusForbidden, "forbidden", "该操作需要管理员权限，请使用 root 或 sudo dclash 执行", ipc.RoleAdmin)
	return false
}

// mihomoProxyAllowedForOperator enforces that non-root operators can browse/select nodes,
// test latency, stream traffic/logs, and close connections, but cannot inject arbitrary
// raw Mihomo config files or restart the core via /api/v1/mihomo/*.
func mihomoProxyAllowedForOperator(method, mihomoPath string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		return true
	}
	p := strings.TrimPrefix(mihomoPath, "/")
	switch {
	case method == http.MethodPut && strings.HasPrefix(p, "proxies/"):
		return true
	case method == http.MethodDelete && (p == "connections" || strings.HasPrefix(p, "connections/")):
		return true
	default:
		return false
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if payload != nil {
		_ = json.NewEncoder(w).Encode(payload)
	}
}

func writeAPIError(w http.ResponseWriter, status int, code, msg string, reqRole ipc.Role) {
	writeJSON(w, status, ipc.APIError{
		StatusCode:   status,
		Code:         code,
		Message:      msg,
		RequiredRole: reqRole,
	})
}
