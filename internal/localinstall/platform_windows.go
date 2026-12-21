package localinstall

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"time"
)

const engineName = "fased-app.exe"
const desktopName = "fased-desktop.exe"
const definitionName = "fased-app.task.xml"

func defaultRoot(home string) string {
	return filepath.Join(home, "AppData", "Local", "Fased App", "app")
}

// UserUpdaterPathUnit is only used on Linux local installations.
func UserUpdaterPathUnit() (string, error) {
	return "", errors.New("user updater unit not used on windows")
}
func supported() error { return nil }
func taskName() string {
	u, e := user.Current()
	if e != nil {
		return "FasedApp-unknown"
	}
	return "FasedApp-" + u.Uid
}
func escape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
func taskArgs(p Paths, o Options) string {
	args := []string{"serve", "--data-dir", p.Data, "--listen", o.Listen}
	if o.Location != "" {
		args = append(args, "--instance-location", o.Location)
	}
	if o.PublicOrigin != "" {
		args = append(args, "--public-origin", o.PublicOrigin)
	}
	for i, a := range args {
		args[i] = syscall.EscapeArg(a)
	}
	return strings.Join(args, " ")
}
func definition(p Paths, o Options) ([]byte, error) {
	if _, e := validateDefinition(p, o); e != nil {
		return nil, e
	}
	u, e := user.Current()
	if e != nil {
		return nil, e
	}
	// InteractiveToken stores no OS password and never requests elevation. The
	// desktop engine ends at logout; always-on VPS is Linux, not this task.
	x := `<?xml version="1.0" encoding="UTF-8"?><Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task"><Triggers></Triggers><Principals><Principal id="Owner"><UserId>` + escape(u.Uid) + `</UserId><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals><Settings><MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy><DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries><StopIfGoingOnBatteries>false</StopIfGoingOnBatteries><ExecutionTimeLimit>PT0S</ExecutionTimeLimit><RestartOnFailure><Interval>PT1M</Interval><Count>3</Count></RestartOnFailure><Enabled>true</Enabled></Settings><Actions Context="Owner"><Exec><Command>` + escape(filepath.Join(p.Root, engineName)) + `</Command><Arguments>` + escape(taskArgs(p, o)) + `</Arguments></Exec></Actions></Task>`
	if o.Autostart {
		x = strings.Replace(x, "<Triggers></Triggers>", "<Triggers><LogonTrigger><Enabled>true</Enabled><UserId>"+escape(u.Uid)+"</UserId></LogonTrigger></Triggers>", 1)
	}
	return encodeTaskXML(x), nil
}

type taskXML struct {
	Triggers struct {
		Logon []struct {
			Enabled string
			UserID  string `xml:"UserId"`
		} `xml:"LogonTrigger"`
	}
	Principals struct {
		Principal struct {
			UserID    string `xml:"UserId"`
			LogonType string
			RunLevel  string
		}
	}
	Actions struct {
		Exec []struct{ Command, Arguments string }
	}
}

func (t *taskXML) normalize() {
	if t.Principals.Principal.RunLevel == "" {
		t.Principals.Principal.RunLevel = "LeastPrivilege"
	}
	for i := range t.Triggers.Logon {
		if t.Triggers.Logon[i].Enabled == "" {
			t.Triggers.Logon[i].Enabled = "true"
		}
	}
}

func scheduler(ctx context.Context, args ...string) ([]byte, error) {
	b, e := exec.CommandContext(ctx, "schtasks.exe", args...).CombinedOutput()
	if e != nil {
		return b, fmt.Errorf("user task scheduler refused %s: %.2048s", args[0], strings.TrimSpace(string(b)))
	}
	return b, nil
}

type taskMatch struct {
	owned, command, logon bool
}

func taskOwnedByUs(ctx context.Context, m Manifest) (taskMatch, error) {
	b, e := scheduler(ctx, "/Query", "/TN", taskName(), "/XML")
	if e != nil {
		return taskMatch{}, nil
	}
	want, e := os.ReadFile(filepath.Join(m.Root, definitionName))
	if e != nil {
		return taskMatch{}, e
	}
	var a, w taskXML
	b = decodeTaskXML(b)
	want = decodeTaskXML(want)
	if err := xml.Unmarshal(b, &a); err != nil {
		return taskMatch{}, fmt.Errorf("cannot decode observed task XML (prefix %.32x): %w", b, err)
	}
	if err := xml.Unmarshal(want, &w); err != nil {
		return taskMatch{}, fmt.Errorf("cannot decode installed task XML: %w", err)
	}
	return compareTasks(a, w)
}

func compareTasks(a, w taskXML) (taskMatch, error) {
	a.normalize()
	w.normalize()
	// A changed trigger requires re-registration, but must not prevent
	// stopping or removing an otherwise identical command.
	if a.Principals == w.Principals && reflect.DeepEqual(a.Actions, w.Actions) {
		return taskMatch{owned: true, command: true, logon: reflect.DeepEqual(a.Triggers, w.Triggers)}, nil
	}
	samePrincipal := a.Principals.Principal == w.Principals.Principal
	sameCmd := len(a.Actions.Exec) == 1 && len(w.Actions.Exec) == 1 && strings.EqualFold(filepath.Clean(a.Actions.Exec[0].Command), filepath.Clean(w.Actions.Exec[0].Command))
	if samePrincipal && sameCmd {
		return taskMatch{owned: true}, nil
	}
	return taskMatch{}, fmt.Errorf("scheduled task identity differs: expected principal=%+v actions=%+v; observed principal=%+v actions=%+v", w.Principals, w.Actions, a.Principals, a.Actions)
}

func taskExists(ctx context.Context, m Manifest) (bool, error) {
	match, err := taskOwnedByUs(ctx, m)
	return match.command, err
}

func register(ctx context.Context, m Manifest) error {
	match, e := taskOwnedByUs(ctx, m)
	if e != nil || (match.command && match.logon) {
		return e
	}
	if match.owned {
		_, e = scheduler(ctx, "/Create", "/TN", taskName(), "/XML", filepath.Join(m.Root, definitionName), "/F")
		return e
	}
	_, e = scheduler(ctx, "/Create", "/TN", taskName(), "/XML", filepath.Join(m.Root, definitionName))
	return e
}

func enable(ctx context.Context, m Manifest) error {
	// Re-apply the verified XML definition (including LogonTrigger when --autostart
	// was enabled on upgrade) only if the existing task belongs to this exact installation.
	return register(ctx, m)
}
func taskStateRunning(ctx context.Context) bool {
	b, err := scheduler(ctx, "/Query", "/TN", taskName(), "/FO", "CSV", "/NH")
	if err != nil {
		return false
	}
	return parseWindowsTaskCSVRunning(b)
}

func waitForTaskNotRunning(ctx context.Context, attempts int) {
	for i := 0; i < attempts; i++ {
		if !taskStateRunning(ctx) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func start(ctx context.Context, m Manifest) error {
	ok, e := taskExists(ctx, m)
	if e != nil {
		return e
	}
	if !ok {
		return errors.New("owned background task is missing")
	}
	// If stop() just terminated the engine and Task Scheduler is still finalizing teardown,
	// wait briefly so <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy> never drops /Run.
	if !coreAlive(ctx, m.Data) {
		waitForTaskNotRunning(ctx, 30)
	}
	_, e = scheduler(ctx, "/Run", "/TN", taskName())
	if e != nil {
		return e
	}
	if !coreAlive(ctx, m.Data) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
		if !coreAlive(ctx, m.Data) && !taskStateRunning(ctx) {
			_, e = scheduler(ctx, "/Run", "/TN", taskName())
		}
	}
	return e
}
func stop(ctx context.Context, m Manifest) error {
	ok, e := taskExists(ctx, m)
	if e != nil || !ok {
		return e
	}
	if !coreAlive(ctx, m.Data) {
		waitForTaskNotRunning(ctx, 30)
		return nil
	}
	_, e = scheduler(ctx, "/End", "/TN", taskName())
	if e != nil {
		return e
	}
	for i := 0; i < 50; i++ {
		if !coreAlive(ctx, m.Data) && !taskStateRunning(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !coreAlive(ctx, m.Data) {
		return nil
	}
	return errors.New("background engine has not stopped")
}
func status(ctx context.Context, m Manifest) (State, error) {
	match, e := taskOwnedByUs(ctx, m)
	if e != nil {
		return State{}, e
	}
	return State{Installed: true, Active: match.command && coreAlive(ctx, m.Data), Autostart: match.command && match.logon && m.Autostart}, nil
}
func unregister(ctx context.Context, m Manifest) error {
	ok, e := taskExists(ctx, m)
	if e != nil || !ok {
		return e
	}
	if coreAlive(ctx, m.Data) {
		if e = stop(ctx, m); e != nil {
			return e
		}
	}
	_, e = scheduler(ctx, "/Delete", "/TN", taskName(), "/F")
	return e
}
