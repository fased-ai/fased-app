package providers

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// The agent can reach only the Google plan and login endpoints. The tunnel
// transports TLS without terminating it or accessing credentials.
func googleResearchHost(host string) bool {
	switch host {
	case "oauth2.googleapis.com:443", "cloudcode-pa.googleapis.com:443", "daily-cloudcode-pa.googleapis.com:443":
		return true
	}
	return false
}

func googleAllowedHost(host string, login bool) bool {
	return googleResearchHost(host) || login && host == "www.googleapis.com:443"
}
func googleTunnel(ctx context.Context, login bool, w http.ResponseWriter, r *http.Request) {
	if r.Method != "CONNECT" || !googleAllowedHost(r.Host, login) || r.URL.Host != r.Host {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	upstream, err := d.DialContext(ctx, "tcp", r.Host)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	client, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { client.Close(); upstream.Close() })
	defer stop()
	if _, err = io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	go func() { io.Copy(upstream, rw.Reader); upstream.Close() }()
	io.Copy(client, upstream)
}

type googleProfile struct{ root, bin, keyRoot string }

func googleResearchProfile(dir string) (googleProfile, error) {
	h, e := os.UserHomeDir()
	p := googleProfile{root: filepath.Join(dir, "research-google", ".gemini"), bin: filepath.Join(h, ".gemini/bin/agy")}
	if e != nil || !filepath.IsAbs(dir) {
		return googleProfile{}, errWorker
	}
	for _, f := range []string{p.root, p.bin, "/usr/bin/bwrap", "/usr/bin/socat1"} {
		info, e := os.Lstat(f)
		if e != nil || info.Mode()&0022 != 0 || (f == p.root && (!info.IsDir() || info.Mode()&0077 != 0)) || (f != p.root && !info.Mode().IsRegular()) {
			return googleProfile{}, errWorker
		}
	}
	return p, nil
}

// One unprivileged process tree per invocation. No ambient home, bus, API keys,
// model tools, desktop sockets, shared work directory or host network namespace.
func (p googleProfile) command(ctx context.Context, args ...string) (*exec.Cmd, func(), error) {
	f, err := os.Open(p.bin)
	if err != nil {
		return nil, nil, errWorker
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil || fmt.Sprintf("%x", h.Sum(nil)) != "043f28fec0cb2dcf11e48e3789bef1c3588ed820a852bb0f02ddcd666132c9b9" {
		return nil, nil, errWorker
	}
	dir, err := os.MkdirTemp("", "fased-plan-")
	if err != nil {
		return nil, nil, err
	}
	login := len(args) == 2 && args[0] == "login" && args[1] == "--no-browser"
	stop, err := p.openKeyring(ctx, dir, login)
	if err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	clean := func() { stop(); os.RemoveAll(dir) }
	settings := filepath.Join(dir, "settings.json")
	if err = os.WriteFile(settings, []byte(`{"useG1Credits":false,"toolPermission":"strict","enableTerminalSandbox":true}`), 0600); err != nil {
		clean()
		return nil, nil, err
	}
	socket := filepath.Join(dir, "proxy")
	l, err := net.Listen("unix", socket)
	if err != nil {
		clean()
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	srv := http.Server{ReadHeaderTimeout: 4 * time.Second, MaxHeaderBytes: 4096, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { googleTunnel(ctx, login, w, r) })}
	go srv.Serve(l)
	cleanup := func() { cancel(); srv.Close(); l.Close(); clean() }
	argv := []string{"--die-with-parent", "--new-session", "--unshare-user", "--unshare-all", "--disable-userns", "--cap-drop", "ALL", "--clearenv",
		"--ro-bind", "/usr/lib64", "/usr/lib64", "--symlink", "usr/lib64", "/lib64",
		"--ro-bind", "/usr/bin/bash", "/bash", "--ro-bind", "/usr/bin/socat1", "/relay",
		"--ro-bind", "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem", "/ca.pem",
		"--ro-bind", p.bin, "/agy", "--ro-bind", socket, "/proxy", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp", "--dir", "/work", "--chdir", "/work",
		"--dir", "/home/task/.gemini/antigravity-cli",
		"--ro-bind", filepath.Join(dir, "bus"), "/run/task-bus", "--setenv", "DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/task-bus",
		"--ro-bind", settings, "/home/task/.gemini/antigravity-cli/settings.json",
		"--setenv", "HOME", "/home/task", "--setenv", "SSL_CERT_FILE", "/ca.pem", "--setenv", "HTTPS_PROXY", "http://127.0.0.1:18643",
		"--", "/bash", "--noprofile", "--norc", "-c", `# The official CLI selects the shared Secret Service login only with this empty marker.
: > "$HOME/.gemini/antigravity-unified-session" || exit 1; /relay TCP4-LISTEN:18643,bind=127.0.0.1,reuseaddr,fork UNIX-CONNECT:/proxy & exec /agy "$@"`, "agy"}
	cmd := exec.CommandContext(ctx, "/usr/bin/bwrap", append(argv, args...)...)
	cmd.Env = []string{"LANG=C.UTF-8"}
	cmd.WaitDelay = time.Second
	return cmd, cleanup, nil
}

func (p googleProfile) identity(ctx context.Context) (string, error) {
	cmd, clean, err := p.command(ctx, "login", "--status")
	if err != nil {
		return "", err
	}
	defer clean()
	out, err := cmd.Output()
	if err != nil || !strings.Contains(string(out), "Signed in as") {
		return "", errors.New("isolated Google login unavailable")
	}
	for _, line := range strings.Split(string(out), "\n") {
		if _, id, ok := strings.Cut(line, "Signed in as "); ok && strings.TrimSpace(id) != "" {
			return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(id)))), nil
		}
	}
	return "", errWorker
}

func (p googleProfile) start(ctx context.Context) (net.Conn, func(), error) {
	cmd, clean, err := p.command(ctx, "acp", "--stdio", "--disable-telemetry", "--include-default-customizations=false", "--sandbox")
	if err != nil {
		return nil, nil, err
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		clean()
		return nil, nil, err
	}
	parent, child := os.NewFile(uintptr(fds[0]), "parent"), os.NewFile(uintptr(fds[1]), "child")
	defer parent.Close()
	defer child.Close()
	c, err := net.FileConn(parent)
	if err != nil {
		clean()
		return nil, nil, err
	}
	cmd.Stdin, cmd.Stdout = child, child
	if err = cmd.Start(); err != nil {
		c.Close()
		clean()
		return nil, nil, err
	}
	return c, func() { c.Close(); cmd.Process.Kill(); cmd.Wait(); clean() }, nil
}

func googleBinding(dir string, v AIConnectionView) string {
	if !ValidConnectionRef(v.Ref) {
		return ""
	}
	p, e := googleResearchProfile(dir)
	if e != nil {
		return ""
	}
	path := filepath.Join(filepath.Dir(p.root), "connection")
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Mode()&0077 != 0 || st.Size() != 108 {
		return ""
	}
	b, e := os.ReadFile(path)
	if e != nil || !strings.HasPrefix(string(b), v.Ref+" ") {
		return ""
	}
	return string(b[44:])
}

func googleTurn(ctx context.Context, dir, id, model, instructions, data string, verify func() error) (Result, error) {
	p, err := googleResearchProfile(dir)
	if err != nil {
		return Result{}, errWorker
	}
	lock, e := os.Open(filepath.Join(filepath.Dir(p.root), "connection"))
	if e != nil {
		return Result{}, errWorker
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return Result{}, errWorker
	}
	if got, e := p.identity(ctx); e != nil || got != id {
		return Result{}, errWorker
	}
	c, stop, e := p.start(ctx)
	if e != nil {
		return Result{}, errWorker
	}
	defer stop()
	return workerTurn(ctx, c, "antigravity", model, instructions, data, verify)
}

func discoverGoogleResearch(ctx context.Context, dir, id string) researchCatalog {
	p, e := googleResearchProfile(dir)
	if e != nil {
		return researchCatalog{}
	}
	return p.discover(ctx, id)
}
func (p googleProfile) discover(ctx context.Context, id string) researchCatalog {
	if got, e := p.identity(ctx); e != nil || got != id {
		return researchCatalog{}
	}
	c, stop, e := p.start(ctx)
	if e != nil {
		return researchCatalog{}
	}
	defer stop()
	conn := newACPConn(c, c)
	res, e := conn.call(ctx, "initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{"terminal": false}})
	if e != nil || res.Error != nil {
		return researchCatalog{}
	}
	res, e = conn.call(ctx, "session/new", map[string]any{"cwd": "/work", "mcpServers": []any{}})
	var data acpSessionNewResult
	if e != nil || res.Error != nil || json.Unmarshal(res.Result, &data) != nil || !includedGooglePlan(data) {
		return researchCatalog{}
	}
	models, _ := antigravityModelsFromSession(data)
	return researchCatalog{identity: id, models: models}
}

// EnrollGoogleTasks never replaces an owner login. Rechecking an existing
// binding uses an empty encrypted keyring and discards the temporary profile.
func EnrollGoogleTasks(ctx context.Context, dir string, accounts []AIConnectionView) error {
	var account AIConnectionView
	for _, v := range accounts {
		if v.Binary != "antigravity" || v.Provider != "google" || v.Disabled {
			continue
		}
		if account.Ref != "" || !ValidConnectionRef(v.Ref) {
			return errors.New("select a single enabled Google sign-in first")
		}
		account = v
	}
	if account.Ref == "" {
		return errors.New("connect Google in AI Providers first")
	}
	target := filepath.Join(dir, "research-google")
	expected := googleBinding(dir, account)
	if st, e := os.Lstat(target); !os.IsNotExist(e) && (e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 || expected == "") {
		return errors.New("existing Google Tasks profile needs review")
	}
	stage, e := os.MkdirTemp(dir, ".google-login-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(stage)
	root := filepath.Join(stage, "research-google")
	if e = os.MkdirAll(filepath.Join(root, ".gemini"), 0700); e != nil {
		return e
	}
	p, e := googleResearchProfile(stage)
	if e != nil {
		return errors.New("check the installed Google runtime and isolation dependencies")
	}
	p.keyRoot = filepath.Join(target, "keyring")
	fmt.Println("Google Tasks · Sign in with the same Google account. Paste the code only here. No prompts or orders will be sent.")
	cmd, clean, e := p.command(ctx, "login", "--no-browser")
	if e != nil {
		return e
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	e = cmd.Run()
	clean()
	if e != nil {
		return errors.New("Google sign-in did not finish")
	}
	id, e := p.identity(ctx)
	if e != nil {
		return e
	}
	if expected != "" && expected != id {
		return errors.New("different Google identity, existing connection unchanged")
	}
	d := p.discover(ctx, id)
	if len(d.models) == 0 {
		return errors.New("included Google model discovery unavailable")
	}
	if expected == "" {
		if e = os.WriteFile(filepath.Join(root, "connection"), []byte(account.Ref+" "+id), 0600); e != nil {
			return e
		}
		if e = unix.Renameat2(unix.AT_FDCWD, root, unix.AT_FDCWD, target, unix.RENAME_NOREPLACE); e != nil {
			return e
		}
	} else if googleBinding(dir, account) != id {
		return errors.New("Google connection changed during sign-in")
	}
	fmt.Printf("Google Tasks verified · %d models. No Task permissions changed.\n", len(d.models))
	return nil
}
