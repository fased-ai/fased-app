package privateaccess

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/tailnet"
)

func validTarget(value string) bool {
	if len(value) > 5 && value[:5] == "unix:" {
		path := value[5:]
		return filepath.IsAbs(path) && filepath.Clean(path) == path && filepath.Base(path) == "tailscale.sock"
	}
	if len(value) > 7 && value[:7] == "http://" {
		_, err := target(value[7:])
		return err == nil
	}
	return false
}

// Route operations modify only one exclusive HTTPS port. Other Serve entries
// are preserved; unknown top-level policy or any Funnel setting fails closed.
func routeParts(p Plan) (string, string, error) {
	if p.Mode != "tailscale" || !validTarget(p.Target) {
		return "", "", errors.New("invalid private route")
	}
	host, port, err := tailnet.Origin(p.Origin)
	if err != nil {
		return "", "", err
	}
	return net.JoinHostPort(host, port), port, nil
}

func inventory(cfg map[string]any) (map[string]any, map[string]any, error) {
	for key := range cfg {
		if key != "TCP" && key != "Web" {
			return nil, nil, errors.New("unsupported Serve/Funnel policy; preserve it")
		}
	}
	read := func(key string) (map[string]any, error) {
		value, found := cfg[key]
		if !found {
			return map[string]any{}, nil
		}
		m, ok := value.(map[string]any)
		if !ok {
			return nil, errors.New("unexpected Serve inventory")
		}
		return m, nil
	}
	tcp, err := read("TCP")
	if err != nil {
		return nil, nil, err
	}
	web, err := read("Web")
	if err != nil {
		return nil, nil, err
	}
	validPort := func(value string) bool {
		n, e := strconv.Atoi(value)
		return e == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == value
	}
	for port := range tcp {
		if !validPort(port) {
			return nil, nil, errors.New("unexpected Serve port identity")
		}
	}
	for name := range web {
		host, port, e := net.SplitHostPort(name)
		if e != nil || host == "" || !validPort(port) {
			return nil, nil, errors.New("unexpected Serve host identity")
		}
	}
	return tcp, web, nil
}

func routeState(cfg map[string]any, p Plan) (string, error) {
	hostport, port, err := routeParts(p)
	if err != nil {
		return "", err
	}
	tcp, web, err := inventory(cfg)
	if err != nil {
		return "", err
	}
	for host := range web {
		if strings.HasSuffix(host, ":"+port) && host != hostport {
			return "", errors.New("private Serve port is already used")
		}
	}
	t, hasTCP := tcp[port]
	w, hasWeb := web[hostport]
	if !hasTCP && !hasWeb {
		return "absent", nil
	}
	expect := expected(p)
	if hasTCP && hasWeb && reflect.DeepEqual(t, expect["TCP"].(map[string]any)[port]) && reflect.DeepEqual(w, expect["Web"].(map[string]any)[hostport]) {
		return "owned", nil
	}
	return "", errors.New("private Serve port or route belongs to another configuration")
}

func routeChange(cfg map[string]any, p Plan, add bool) (map[string]any, error) {
	state, err := routeState(cfg, p)
	if err != nil {
		return nil, err
	}
	if add && state != "absent" || !add && state != "owned" {
		return nil, errors.New("private route state changed; preserve it")
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var next map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&next) != nil {
		return nil, errors.New("invalid Serve inventory")
	}
	hostport, port, _ := routeParts(p)
	tcp, web, _ := inventory(next)
	if add {
		tcp[port] = map[string]any{"HTTPS": true}
		web[hostport] = map[string]any{"Handlers": map[string]any{"/": map[string]any{"Proxy": p.Target}}}
		next["TCP"], next["Web"] = tcp, web
	} else {
		delete(tcp, port)
		delete(web, hostport)
		if len(tcp) == 0 {
			delete(next, "TCP")
		} else {
			next["TCP"] = tcp
		}
		if len(web) == 0 {
			delete(next, "Web")
		} else {
			next["Web"] = web
		}
	}
	return next, nil
}

// routeDeltaAllowed proves that the complete new inventory differs from the
// old one only by one receipt-owned route or its recorded in-place handoff.
func routeDeltaAllowed(before, after map[string]any, plans []Plan, owns, mayAdd func(Plan) bool) bool {
	for _, p := range plans {
		if !owns(p) {
			continue
		}
		oldState, oldErr := routeState(before, p)
		newState, newErr := routeState(after, p)
		if oldErr == nil && newErr == nil && oldState != newState && (oldState != "absent" || mayAdd(p)) {
			next, err := routeChange(before, p, oldState == "absent")
			if err == nil && reflect.DeepEqual(next, after) {
				return true
			}
		}
		if oldErr != nil || oldState != "owned" {
			continue
		}
		for _, q := range plans {
			if q.Origin != p.Origin || q.Target == p.Target || !owns(q) || !mayAdd(q) {
				continue
			}
			state, err := routeState(after, q)
			if err != nil || state != "owned" {
				continue
			}
			removed, err := routeChange(before, p, false)
			if err != nil {
				continue
			}
			next, err := routeChange(removed, q, true)
			if err == nil && reflect.DeepEqual(next, after) {
				return true
			}
		}
	}
	return false
}
