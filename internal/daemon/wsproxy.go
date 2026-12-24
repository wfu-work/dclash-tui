package daemon

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

var wsUpgrader = websocket.Upgrader{
	CheckOrigin: func(*http.Request) bool { return true },
}

// handleMihomoProxy forwards REST and WebSocket traffic from /api/v1/mihomo/*
// to the internal loopback Mihomo controller, injecting the secret bearer token.
func (s *Server) handleMihomoProxy(w http.ResponseWriter, r *http.Request) {
	targetPath := strings.TrimPrefix(r.URL.Path, "/api/v1/mihomo")
	if targetPath == "" {
		targetPath = "/"
	}
	if !strings.HasPrefix(targetPath, "/") {
		targetPath = "/" + targetPath
	}

	// Enforce RBAC for mutating Mihomo controller requests.
	if peerUIDFromContext(r.Context()) != 0 && !mihomoProxyAllowedForOperator(r.Method, targetPath) {
		requireAdmin(w, r)
		return
	}

	if s.mihomoAPI == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "mihomo_unavailable", "Mihomo API client not configured", "")
		return
	}

	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		s.proxyMihomoWS(w, r, targetPath)
		return
	}

	baseURL, err := url.Parse(s.mihomoAPI.BaseURL())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "bad_upstream", err.Error(), "")
		return
	}
	upstreamURL := *baseURL
	upstreamURL.Path = targetPath
	upstreamURL.RawQuery = r.URL.RawQuery

	req, err := http.NewRequestWithContext(r.Context(), r.Method, upstreamURL.String(), r.Body)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", err.Error(), "")
		return
	}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	if secret := s.mihomoAPI.Secret(); secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "mihomo_unreachable", err.Error(), "")
		return
	}
	defer resp.Body.Close()

	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (s *Server) proxyMihomoWS(w http.ResponseWriter, r *http.Request, targetPath string) {
	wsPath := targetPath
	if r.URL.RawQuery != "" {
		wsPath += "?" + r.URL.RawQuery
	}
	upConn, err := s.mihomoAPI.DialWS(r.Context(), wsPath)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "mihomo_ws_unreachable", err.Error(), "")
		return
	}
	defer upConn.Close()

	downConn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer downConn.Close()

	errCh := make(chan error, 2)
	go func() {
		for {
			mt, msg, err := upConn.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}
			if err := downConn.WriteMessage(mt, msg); err != nil {
				errCh <- err
				return
			}
		}
	}()
	go func() {
		for {
			mt, msg, err := downConn.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}
			if err := upConn.WriteMessage(mt, msg); err != nil {
				errCh <- err
				return
			}
		}
	}()
	<-errCh
}
