//go:build fased_paper_pair && !fasedqa8

package main

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// Both slots use the same reviewed source. A rollback changes executables,
// never the ledger or the authority counter. Only primary can bootstrap.
var paperSlot string

func entry() error {
	if err := validateRuntimeUID(os.Getuid(), os.Geteuid()); err != nil {
		return err
	}
	return paperEntry(os.Args[1:], paperSlot)
}

func paperEntry(args []string, slot string) error {
	bad := errors.New("expected enrolled Paper role, private paths and exact prior generation")
	if slot != "primary" && slot != "rollback" || len(args) == 0 {
		return bad
	}
	switch args[0] {
	case "version":
		if len(args) != 1 {
			return bad
		}
		_, err := fmt.Fprintln(os.Stdout, core.Version, "Paper", slot)
		return err
	case "paper-failover-check":
		return paperFailoverCheck(args[1:], os.Stdin, os.Stdout)
	case "paper-core":
		if len(args) != 6 {
			return bad
		}
	case "paper-signer":
		if len(args) != 5 {
			return bad
		}
	default:
		return bad
	}
	dir, app, owner := args[1], args[2], args[3]
	for _, path := range []string{dir, app, owner} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.TrimSpace(path) != path || strings.ContainsAny(path, "\r\n") {
			return bad
		}
	}
	if app == owner {
		return bad
	}
	if args[0] == "paper-signer" {
		return custody.RunPairedDaemon(dir, app, owner, args[4], os.Stdout, os.Stderr)
	}
	addr, err := netip.ParseAddrPort(args[4])
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		return bad
	}
	after, err := strconv.ParseUint(args[5], 10, 63)
	if err != nil || strconv.FormatUint(after, 10) != args[5] || slot == "rollback" && after == 0 {
		return bad
	}
	return serveInstalledRuntimeWithStage4("", dir, args[4], "", "local", "", "", 0, false, false, false, true, false, false, app, owner, "", "", os.Stdout, &after, core.TestnetExecutionConfig{Profile: venuecrypto.ExecutionProfileOff})
}
