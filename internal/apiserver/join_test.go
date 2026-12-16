package apiserver

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJoinScriptEndpoint(t *testing.T) {
	_, h := newTestServer(t)

	// Missing or invalid token is rejected.
	rec := doJSON(t, h, "GET", "/v1/join.sh?token=wrong", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad token, got %d", rec.Code)
	}

	// Shell injection characters in node_id are rejected.
	rec = doJSON(t, h, "GET", "/v1/join.sh?token=test-token&node_id=bad%3Brm", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsafe node_id, got %d", rec.Code)
	}

	// Valid request returns POSIX sh script with provider/node_id/token.
	rec = doJSON(t, h, "GET", "/v1/join.sh?token=test-token&node_id=azure-vm-01&provider=azure&runtime=docker&control_plane=http://100.73.198.60:8443", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("join.sh status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`#!/bin/sh`,
		`CONTROL_PLANE="http://100.73.198.60:8443"`,
		`TOKEN="test-token"`,
		`PROVIDER="azure"`,
		`NODE_ID="azure-vm-01"`,
		`/v1/agent/binary?os=${OS}&arch=${ARCH}&token=${TOKEN}`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("join.sh missing %q in:\n%s", want, body)
		}
	}

	// Omitting node_id falls back to remote hostname.
	rec = doJSON(t, h, "GET", "/v1/join.sh?token=test-token&provider=gcp", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("join.sh without node_id status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "hostname") {
		t.Fatalf("expected hostname fallback when node_id omitted")
	}
}

func TestAgentBinaryEndpoint(t *testing.T) {
	srv, h := newTestServer(t)
	dir := t.TempDir()
	binPath := filepath.Join(dir, "servez-agent-linux-amd64")
	if err := os.WriteFile(binPath, []byte("ELF-FAKE-BINARY"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv.WithAgentBinaryDir(dir)

	rec := doJSON(t, h, "GET", "/v1/agent/binary?os=linux&arch=amd64&token=wrong", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	rec = doJSON(t, h, "GET", "/v1/agent/binary?os=plan9&arch=amd64&token=test-token", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported os, got %d", rec.Code)
	}

	rec = doJSON(t, h, "GET", "/v1/agent/binary?os=linux&arch=amd64&token=test-token", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("binary download status = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "ELF-FAKE-BINARY" {
		t.Fatalf("unexpected binary payload: %q", rec.Body.String())
	}
}
