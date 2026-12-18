//go:build fasedqa8 && linux

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/qa8"
)

// The QA binary has no install, update, ordinary serve or unrestricted daemon
// command. Both roles are launched from the same read-only file in separate
// mount, PID and network namespaces. The app cannot mount the signer store.
func entry() error {
	if len(os.Args) != 3 || os.Geteuid() == 0 {
		return errors.New("use the isolated QA8 launcher as a non-root user")
	}
	slot, err := strconv.ParseUint(os.Args[2], 10, 64)
	if err != nil || slot == 0 {
		return errors.New("provide an existing eight-shard round number")
	}
	links, err := net.Interfaces()
	if err != nil || len(links) != 1 || links[0].Flags&net.FlagLoopback == 0 {
		return errors.New("QA8 requires a private loopback-only namespace")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err = custody.VerifyQA8(ctx, nil, slot); err != nil {
		return err
	}
	const socket = "/ipc/app.sock"
	const owner = "/ipc/owner.sock"
	switch os.Args[1] {
	case "verify":
		fmt.Printf("QA8 verified private genesis, program, ledger and eight shards at round %d\n", slot)
		return nil
	case "signer":
		return signerDaemonCommand([]string{"--data-dir", "/state", "--socket", socket, "--owner-socket", owner, "--forbid-mainnet-custody", "--allow-loopback-rpc", "--allow-insecure-dev-kek"}, os.Stdout, os.Stderr)
	case "client":
		cli, e := custody.NewSocketClient(socket)
		if e != nil {
			return e
		}
		status, e := cli.SecurityStatus(ctx)
		cli.Close()
		if e != nil {
			return fmt.Errorf("QA8 signer unavailable: %w", e)
		}
		if !status.ProcessIsolated {
			return errors.New("QA8 requires a separate signer")
		}
		if e = status.MiningCompatibility.Check(); e != nil {
			return e
		}
		if e = os.Setenv("FASED_WEN_DEVNET_RPC_URL", qa8.RPC); e != nil {
			return e
		}
		return run([]string{"serve", "--data-dir", "/state", "--listen", "127.0.0.1:17338", "--custody-socket", socket, "--custody-owner-socket", owner, "--allow-loopback-rpc", "--forbid-live-custody"}, os.Stdin, os.Stdout, os.Stderr)
	default:
		return errors.New("unsupported QA8 command")
	}
}
