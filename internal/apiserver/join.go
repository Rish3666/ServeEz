package apiserver

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var safeSlugRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// WithAgentBinaryDir configures a directory containing pre-built
// `servez-agent-<os>-<arch>` binaries for GET /v1/agent/binary.
func (s *Server) WithAgentBinaryDir(dir string) *Server {
	s.agentBinDir = dir
	return s
}

// WithListenAddr records the control plane's listen address (e.g. ":8443") so
// advertised join URLs use the control plane's port even behind a local proxy.
func (s *Server) WithListenAddr(addr string) *Server {
	s.listenAddr = addr
	return s
}

func (s *Server) handleJoinScript(w http.ResponseWriter, r *http.Request) {
	if s.killSwitch {
		writeError(w, http.StatusForbidden, "control is disabled (kill switch)")
		return
	}
	q := r.URL.Query()
	token := q.Get("token")
	if s.joinToken != "" && token != s.joinToken {
		writeError(w, http.StatusUnauthorized, "invalid join token")
		return
	}
	if !safeSlugRe.MatchString(token) {
		writeError(w, http.StatusBadRequest, "invalid token format")
		return
	}

	nodeID := strings.TrimSpace(q.Get("node_id"))
	if nodeID != "" && !safeSlugRe.MatchString(nodeID) {
		writeError(w, http.StatusBadRequest, "invalid node_id")
		return
	}
	provider := strings.TrimSpace(q.Get("provider"))
	if provider == "" {
		provider = "local"
	}
	if !safeSlugRe.MatchString(provider) {
		writeError(w, http.StatusBadRequest, "invalid provider")
		return
	}
	rt := strings.TrimSpace(q.Get("runtime"))
	if rt == "" {
		rt = "docker"
	}
	if !safeSlugRe.MatchString(rt) {
		writeError(w, http.StatusBadRequest, "invalid runtime")
		return
	}

	ctrl := strings.TrimSpace(q.Get("control_plane"))
	if ctrl == "" {
		ctrl = s.advertiseURL(r)
	} else if !isSafeHTTPURL(ctrl) {
		writeError(w, http.StatusBadRequest, "invalid control_plane URL")
		return
	}
	ctrl = strings.TrimRight(ctrl, "/")

	nodeAssign := `NODE_ID="$(hostname -s 2>/dev/null || hostname)"`
	if nodeID != "" {
		nodeAssign = fmt.Sprintf(`NODE_ID=%q`, nodeID)
	}

	script := fmt.Sprintf(`#!/bin/sh
set -eu

CONTROL_PLANE=%q
TOKEN=%q
PROVIDER=%q
RUNTIME=%q
%s

UNAME_S="$(uname -s)"
case "$UNAME_S" in
  Linux)  OS="linux" ;;
  Darwin) OS="darwin" ;;
  *) echo "Unsupported OS: $UNAME_S" >&2; exit 1 ;;
esac

UNAME_M="$(uname -m)"
case "$UNAME_M" in
  x86_64|amd64)  ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "Unsupported architecture: $UNAME_M" >&2; exit 1 ;;
esac

BIN="/tmp/servez-agent"
TMP="${BIN}.tmp.$$"
URL="${CONTROL_PLANE}/v1/agent/binary?os=${OS}&arch=${ARCH}&token=${TOKEN}"

echo "Downloading servez-agent (${OS}/${ARCH}) from ${CONTROL_PLANE}..."
if command -v curl >/dev/null 2>&1; then
  curl -fsSL "$URL" -o "$TMP"
elif command -v wget >/dev/null 2>&1; then
  wget -qO "$TMP" "$URL"
else
  echo "curl or wget is required" >&2
  exit 1
fi
chmod +x "$TMP"
mv "$TMP" "$BIN"

DATA_DIR="/tmp/servez-agent-data"
LOG="/tmp/servez-agent-${NODE_ID}.log"

if [ "${SERVEZ_FOREGROUND:-0}" = "1" ]; then
  exec "$BIN" \
    --control-plane="$CONTROL_PLANE" \
    --token="$TOKEN" \
    --node-id="$NODE_ID" \
    --provider="$PROVIDER" \
    --runtime="$RUNTIME" \
    --data-dir="$DATA_DIR"
fi

if command -v pkill >/dev/null 2>&1; then
  pkill -x servez-agent 2>/dev/null || true
fi

nohup "$BIN" \
  --control-plane="$CONTROL_PLANE" \
  --token="$TOKEN" \
  --node-id="$NODE_ID" \
  --provider="$PROVIDER" \
  --runtime="$RUNTIME" \
  --data-dir="$DATA_DIR" >"$LOG" 2>&1 </dev/null &
PID=$!
sleep 1

if kill -0 "$PID" 2>/dev/null; then
  echo "Connected node ${NODE_ID} (${PROVIDER}/${RUNTIME}, ${OS}/${ARCH}) -> ${CONTROL_PLANE} (pid ${PID}, log ${LOG})"
else
  echo "servez-agent failed to stay running; check ${LOG}:" >&2
  cat "$LOG" >&2 || true
  exit 1
fi
`, ctrl, token, provider, rt, nodeAssign)

	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(script))
}

func (s *Server) handleAgentBinary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	token := q.Get("token")
	if s.joinToken != "" && token != s.joinToken {
		writeError(w, http.StatusUnauthorized, "invalid join token")
		return
	}
	goos := q.Get("os")
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := q.Get("arch")
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if (goos != "linux" && goos != "darwin") || (goarch != "amd64" && goarch != "arm64") {
		writeError(w, http.StatusBadRequest, "unsupported os/arch")
		return
	}

	path, err := s.resolveAgentBinary(goos, goarch)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="servez-agent-%s-%s"`, goos, goarch))
	http.ServeFile(w, r, path)
}

func (s *Server) resolveAgentBinary(goos, goarch string) (string, error) {
	name := fmt.Sprintf("servez-agent-%s-%s", goos, goarch)
	if s.agentBinDir != "" {
		p := filepath.Join(s.agentBinDir, name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
		if goos == runtime.GOOS && goarch == runtime.GOARCH {
			p := filepath.Join(s.agentBinDir, "servez-agent")
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p, nil
			}
		}
	}

	if goos == runtime.GOOS && goarch == runtime.GOARCH {
		if exe, err := os.Executable(); err == nil {
			sib := filepath.Join(filepath.Dir(exe), "servez-agent")
			if info, err := os.Stat(sib); err == nil && !info.IsDir() {
				return sib, nil
			}
		}
	}

	cacheDir := filepath.Join(os.TempDir(), "servez-agent-cache")
	cachePath := filepath.Join(cacheDir, name)

	s.buildMu.Lock()
	defer s.buildMu.Unlock()

	if info, err := os.Stat(cachePath); err == nil && !info.IsDir() && info.Size() > 0 {
		return cachePath, nil
	}

	repoRoot := findRepoRoot()
	if repoRoot == "" {
		return "", fmt.Errorf("servez-agent binary for %s/%s not found and repo source unavailable", goos, goarch)
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	tmpPath := cachePath + ".tmp"
	cmd := exec.Command("go", "build", "-o", tmpPath, "./cmd/servez-agent")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("build servez-agent (%s/%s): %v: %s", goos, goarch, err, strings.TrimSpace(string(out)))
	}
	if err := os.Rename(tmpPath, cachePath); err != nil {
		return "", err
	}
	return cachePath, nil
}

func findRepoRoot() string {
	candidates := []string{}
	if env := os.Getenv("SERVEZ_REPO_DIR"); env != "" {
		candidates = append(candidates, env)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, wd)
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Dir(exe))
	}
	for _, start := range candidates {
		dir := start
		for i := 0; i < 6; i++ {
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
				if _, err := os.Stat(filepath.Join(dir, "cmd/servez-agent/main.go")); err == nil {
					return dir
				}
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return ""
}

func (s *Server) advertiseURL(r *http.Request) string {
	scheme := "http"
	if r != nil && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) {
		scheme = "https"
	}
	host := ""
	port := "8443"
	if r != nil && r.Host != "" {
		if h, p, err := net.SplitHostPort(r.Host); err == nil {
			host = h
			if p != "" {
				port = p
			}
		} else {
			host = r.Host
			port = ""
		}
	}
	if host != "" && !isLoopbackHost(host) {
		if port != "" {
			return scheme + "://" + net.JoinHostPort(host, port)
		}
		return scheme + "://" + host
	}
	if ip := detectReachableIPv4(); ip != "" {
		if _, lp, err := net.SplitHostPort(s.listenAddr); err == nil && lp != "" {
			port = lp
		}
		if port == "" {
			port = "8443"
		}
		return scheme + "://" + net.JoinHostPort(ip, port)
	}
	if port != "" {
		return scheme + "://127.0.0.1:" + port
	}
	return scheme + "://127.0.0.1"
}

func isLoopbackHost(host string) bool {
	h := strings.Trim(host, "[]")
	if strings.EqualFold(h, "localhost") || h == "127.0.0.1" || h == "::1" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func detectReachableIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	_, tailscaleNet, _ := net.ParseCIDR("100.64.0.0/10")
	var lanFallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			if tailscaleNet != nil && tailscaleNet.Contains(ip4) {
				return ip4.String()
			}
			if lanFallback == "" {
				lanFallback = ip4.String()
			}
		}
	}
	return lanFallback
}

func isSafeHTTPURL(raw string) bool {
	if strings.ContainsAny(raw, " \t\r\n'\"`$;|&<>") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
