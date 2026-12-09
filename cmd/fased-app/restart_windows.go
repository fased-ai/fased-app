//go:build windows

package main

import (
	"errors"
	"fmt"
	"os/exec"
	"os/user"
	"regexp"
	"strings"
	"syscall"
)

var errProcessRestartRequested = errors.New("restart requested")
var windowsSIDRe = regexp.MustCompile(`^S-[0-9]+(-[0-9]+)+$`)

func windowsRestartTaskName(uid string, args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "--instance-location=remote" || (args[i] == "--instance-location" && i+1 < len(args) && strings.EqualFold(strings.TrimSpace(args[i+1]), "remote")) {
			return "FasedServer-" + uid
		}
	}
	return "FasedApp-" + uid
}

func restartProcessInPlace(_ string, args, _ []string) error {
	if u, err := user.Current(); err == nil && windowsSIDRe.MatchString(u.Uid) {
		taskName := windowsRestartTaskName(u.Uid, args)
		// Best-effort fast restart handoff right after this process exits with code 75;
		// Task Scheduler <RestartOnFailure> also guarantees automatic recovery within 1m.
		cmd := exec.Command("cmd.exe", "/d", "/c", fmt.Sprintf(`ping -n 3 127.0.0.1 >nul & schtasks.exe /Run /TN "%s" >nul 2>&1`, taskName))
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | 0x08000000, // CREATE_NO_WINDOW
		}
		_ = cmd.Start()
	}
	return errProcessRestartRequested
}
