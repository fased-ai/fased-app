package providers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/godbus/dbus/v5"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// This session bus has no activation directories. Only the isolated Google
// profile uses it. The desktop secret service never enters the sandbox.
func (p googleProfile) openKeyring(ctx context.Context, dir string, enroll bool) (func(), error) {
	if os.Getenv("CREDENTIALS_DIRECTORY") != "" {
		return nil, errWorker
	}
	root := filepath.Join(filepath.Dir(p.root), "keyring")
	if enroll {
		if err := os.MkdirAll(root, 0700); err != nil {
			return nil, err
		}
	}
	if st, e := os.Lstat(root); e != nil || !st.IsDir() || st.Mode()&0077 != 0 {
		return nil, errWorker
	}
	keyRoot := root
	if p.keyRoot != "" {
		keyRoot = p.keyRoot
	}
	key, e := (providersecrets.Native{}).Key(ctx, fmt.Sprintf("google-research-%x", sha256.Sum256([]byte(keyRoot))), enroll)
	if e != nil {
		return nil, e
	}
	defer clear(key)
	pass := make([]byte, hex.EncodedLen(len(key)))
	hex.Encode(pass, key)
	defer clear(pass)
	ctx, cancel := context.WithCancel(ctx)
	addr := "unix:path=" + filepath.Join(dir, "bus")
	config := filepath.Join(dir, "bus.conf")
	if e = os.WriteFile(config, []byte(`<busconfig><listen>unix:tmpdir=/tmp</listen><type>session</type><auth>EXTERNAL</auth><policy context="default"><allow user="*"/><allow own="org.freedesktop.secrets"/><allow own="org.gnome.keyring"/><allow send_destination="*"/><allow receive_sender="*"/></policy></busconfig>`), 0600); e != nil {
		cancel()
		return nil, e
	}
	bus := exec.CommandContext(ctx, "/usr/bin/dbus-daemon", "--nofork", "--config-file="+config, "--address="+addr)
	bus.Env = []string{"HOME=" + root}
	if e = bus.Start(); e != nil {
		cancel()
		return nil, e
	}
	stop := func() { cancel(); bus.Wait() }
	var c *dbus.Conn
	for i := 0; i < 80; i++ {
		c, e = dbus.Connect(addr)
		if e == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if e != nil {
		stop()
		return nil, fmt.Errorf("private bus unavailable: %w", e)
	}
	defer c.Close()
	h, _ := os.UserHomeDir()
	lib := filepath.Join(h, ".local/lib/fased-app/task-keyring")
	k := exec.CommandContext(ctx, filepath.Join(lib, "gnome-keyring-daemon"), "--foreground", "--unlock", "--components=secrets", "--control-directory="+dir)
	k.Env = []string{"HOME=" + root, "XDG_RUNTIME_DIR=" + dir, "DBUS_SESSION_BUS_ADDRESS=" + addr, "LD_LIBRARY_PATH=" + lib, "PATH=/usr/bin:/bin"}
	k.Stdin = bytes.NewReader(pass)
	if e = k.Start(); e != nil {
		stop()
		return nil, e
	}
	for i := 0; i < 100; i++ {
		var path dbus.ObjectPath
		if c.Object("org.freedesktop.secrets", "/org/freedesktop/secrets").CallWithContext(ctx, "org.freedesktop.Secret.Service.ReadAlias", 0, "default").Store(&path) == nil && path.IsValid() && path != "/" {
			v, err := c.Object("org.freedesktop.secrets", path).GetProperty("org.freedesktop.Secret.Collection.Locked")
			if err == nil && v.Value() == false {
				return func() { stop(); k.Wait() }, nil
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	k.Wait()
	return nil, fmt.Errorf("private keyring locked")
}
