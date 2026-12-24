package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestClientOverUnixSocketAndErrorDecoding(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "dc-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(StatusResponse{
			Role:          RoleOperator,
			Mode:          "rule",
			DaemonVersion: "v0.1.0",
			MihomoRunning: true,
			MihomoVersion: "v1.19.0",
			MixedPort:     7890,
		})
	})
	mux.HandleFunc("/api/v1/docker/toggle", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(APIError{
			StatusCode:   http.StatusForbidden,
			Code:         "forbidden",
			Message:      "admin privileges required",
			RequiredRole: RoleAdmin,
		})
	})

	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	client := NewClient(sockPath)
	st, err := client.Status(context.Background())
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.Role != RoleOperator || st.Mode != "rule" || !st.MihomoRunning || st.MixedPort != 7890 {
		t.Fatalf("unexpected status: %+v", st)
	}

	_, err = client.DockerToggle(context.Background(), DockerToggleRequest{Enabled: true})
	if err == nil {
		t.Fatalf("expected 403 error from DockerToggle")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %T (%v)", err, err)
	}
	if apiErr.Code != "forbidden" || apiErr.RequiredRole != RoleAdmin || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("unexpected APIError: %+v", apiErr)
	}
}
