package localinstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/core"
)

// InspectService is only for the unqualified CLI status display. Never use
// a separately launched Core as authority for receipt-based operations.
func InspectService(ctx context.Context, paths Paths, implicit bool) (State, error) {
	state, err := Status(ctx, paths)
	if !implicit || !errors.Is(err, errLegacySigner) {
		return state, err
	}
	p, e := serviceProperties(ctx)
	if e != nil {
		return State{}, e
	}
	pid, e := strconv.Atoi(p["MainPID"])
	if e != nil || pid <= 1 || p["ActiveState"] != "active" {
		return State{}, err
	}
	proc := filepath.Join("/proc", strconv.Itoa(pid))
	running, e := os.Stat(filepath.Join(proc, "exe"))
	self, se := os.Stat("/proc/self/exe")
	if e != nil || se != nil || !os.SameFile(running, self) {
		return State{}, err
	}
	raw, e := os.ReadFile(filepath.Join(proc, "cmdline"))
	if e != nil {
		return State{}, e
	}
	dir, listen := localServiceArgs(strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00"))
	if dir == "" || dir == paths.Data || listen == "" {
		return State{}, err
	}
	client, e := core.NewClient(ctx, dir)
	if e != nil {
		return State{}, e
	}
	defer client.Close()
	if client.Endpoint.URL != "http://"+listen || client.Endpoint.PublicOrigin != "" {
		return State{}, err
	}
	return State{Installed: true, Active: true, Autostart: p["UnitFileState"] == "enabled", Location: "local", URL: client.Endpoint.URL, LegacyReceipt: "0.1.10", ReadOnly: true, UpdateBlocked: true}, nil
}

func localServiceArgs(args []string) (string, string) {
	if len(args) < 2 || args[1] != "serve" {
		return "", ""
	}
	values := map[string]string{}
	for i := 2; i < len(args); i++ {
		key, val, inline := strings.Cut(args[i], "=")
		key = strings.TrimLeft(key, "-")
		switch key {
		case "public-origin", "remote-transport", "provider-fixture":
			return "", ""
		case "data-dir", "listen", "instance-location":
			if !inline {
				i++
				if i == len(args) {
					return "", ""
				}
				val = args[i]
			}
			if _, seen := values[key]; seen {
				return "", ""
			}
			values[key] = val
		}
	}
	if values["instance-location"] != "local" || !filepath.IsAbs(values["data-dir"]) {
		return "", ""
	}
	return filepath.Clean(values["data-dir"]), values["listen"]
}
