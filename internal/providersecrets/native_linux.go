//go:build linux

package providersecrets

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// Secret Service is the desktop OS keyring. Remote system services instead
// receive their key from systemd's encrypted credential facility. No prompts,
// helper process, plaintext-file fallback or remote network are used here.
func (Native) Key(ctx context.Context, instance string, create bool) ([]byte, error) {
	if os.Geteuid() == 0 || instance == "" {
		return nil, ErrUnavailable
	}
	if directory := os.Getenv("CREDENTIALS_DIRECTORY"); directory != "" {
		userCredPrefix := fmt.Sprintf("/run/user/%d/credentials/", os.Geteuid())
		if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory ||
			(!strings.HasPrefix(directory, "/run/credentials/") && !strings.HasPrefix(directory, userCredPrefix)) {
			return nil, ErrUnavailable
		}
		// Prefer the consolidated fased-app-master-key systemd credential, falling back
		// seamlessly to legacy fased-provider-task-key on upgraded hosts.
		var f *os.File
		var err error
		for _, credName := range []string{AppMasterKeyName, CredentialName} {
			name := filepath.Join(directory, credName)
			f, err = os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
			if err == nil {
				break
			}
		}
		if err != nil {
			return nil, ErrUnavailable
		}
		defer f.Close()
		return readServiceCredential(f)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	address := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if address == "" {
		address = fmt.Sprintf("unix:path=/run/user/%d/bus", os.Geteuid())
	}
	if !strings.HasPrefix(address, "unix:") || strings.Contains(address, ";") {
		return nil, ErrUnavailable
	}
	conn, err := dbus.Connect(address)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer conn.Close()
	var owned bool
	if err = conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, "org.freedesktop.secrets").Store(&owned); err != nil || !owned {
		return nil, ErrUnavailable
	}
	service := conn.Object("org.freedesktop.secrets", "/org/freedesktop/secrets")
	attrs := map[string]string{"application": "fased", "instance": instance, "purpose": "provider-task-access"}
	var unlocked, locked []dbus.ObjectPath
	if err = service.CallWithContext(ctx, "org.freedesktop.Secret.Service.SearchItems", 0, attrs).Store(&unlocked, &locked); err != nil || len(locked) > 0 || len(unlocked) > 1 {
		return nil, ErrUnavailable
	}
	var collection dbus.ObjectPath
	if len(unlocked) == 0 {
		if err = service.CallWithContext(ctx, "org.freedesktop.Secret.Service.ReadAlias", 0, "default").Store(&collection); err != nil || !collection.IsValid() || collection == "/" {
			return nil, ErrUnavailable
		}
		var property dbus.Variant
		if err = conn.Object("org.freedesktop.secrets", collection).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, "org.freedesktop.Secret.Collection", "Locked").Store(&property); err != nil {
			return nil, ErrUnavailable
		}
		collectionLocked, ok := property.Value().(bool)
		if !ok || collectionLocked {
			return nil, ErrUnavailable
		}
		if !create {
			return nil, ErrMissing
		}
		// The desktop sandbox mounts /run/user read-only. Hold a name on
		// the same bus as the collection until this private connection closes.
		// Recheck under the lock in case another startup created the item.
		if !acquireSecretServiceLock(ctx, conn, instance) {
			return nil, ErrUnavailable
		}
		if err = service.CallWithContext(ctx, "org.freedesktop.Secret.Service.SearchItems", 0, attrs).Store(&unlocked, &locked); err != nil || len(locked) > 0 || len(unlocked) > 1 {
			return nil, ErrUnavailable
		}
	}
	var output dbus.Variant
	var session dbus.ObjectPath
	if err = service.CallWithContext(ctx, "org.freedesktop.Secret.Service.OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&output, &session); err != nil || !session.IsValid() || session == "/" {
		return nil, ErrUnavailable
	}
	defer conn.Object("org.freedesktop.secrets", session).CallWithContext(ctx, "org.freedesktop.Secret.Session.Close", 0)
	type secret struct {
		Session     dbus.ObjectPath
		Parameters  []byte
		Value       []byte
		ContentType string
	}
	if len(unlocked) == 1 {
		var value secret
		if err = conn.Object("org.freedesktop.secrets", unlocked[0]).CallWithContext(ctx, "org.freedesktop.Secret.Item.GetSecret", 0, session).Store(&value); err != nil || value.Session != session || len(value.Parameters) != 0 || len(value.Value) != 32 {
			clear(value.Value)
			return nil, ErrUnavailable
		}
		return value.Value, nil
	}
	key := make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		return nil, err
	}
	properties := map[string]dbus.Variant{"org.freedesktop.Secret.Item.Label": dbus.MakeVariant("Fased background access"), "org.freedesktop.Secret.Item.Attributes": dbus.MakeVariant(attrs)}
	var item, prompt dbus.ObjectPath
	if err = conn.Object("org.freedesktop.secrets", collection).CallWithContext(ctx, "org.freedesktop.Secret.Collection.CreateItem", 0, properties, secret{session, []byte{}, key, "application/octet-stream"}, false).Store(&item, &prompt); err != nil || prompt != "/" || !item.IsValid() || item == "/" {
		clear(key)
		return nil, ErrUnavailable
	}
	return key, nil
}

func readServiceCredential(f *os.File) ([]byte, error) {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != 32 {
		return nil, ErrUnavailable
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != uint32(os.Geteuid()) && owner.Uid != 0 {
		return nil, ErrUnavailable
	}
	if info.Mode().Perm() != 0400 {
		// systemd prefers a root-owned file with a named service-UID read ACL.
		// Its ACL mask appears as 0440 in stat; that is not generic group access.
		if info.Mode().Perm() != 0440 {
			return nil, ErrUnavailable
		}
		acl := make([]byte, 44)
		n, err := unix.Fgetxattr(int(f.Fd()), "system.posix_acl_access", acl)
		if err != nil || n != len(acl) || !exactServiceACL(acl, uint32(os.Geteuid())) {
			return nil, ErrUnavailable
		}
	}
	key := make([]byte, 32)
	if _, err = f.ReadAt(key, 0); err != nil {
		clear(key)
		return nil, ErrUnavailable
	}
	return key, nil
}

func exactServiceACL(acl []byte, uid uint32) bool {
	if len(acl) != 44 || binary.LittleEndian.Uint32(acl) != 2 {
		return false
	}
	// Linux POSIX ACL v2, canonical order. No additional users/groups, write,
	// execute, group-owner access, other access or broader effective mask.
	for i, e := range [][3]uint32{{1, 4, ^uint32(0)}, {2, 4, uid}, {4, 0, ^uint32(0)}, {16, 4, ^uint32(0)}, {32, 0, ^uint32(0)}} {
		o := 4 + i*8
		if uint32(binary.LittleEndian.Uint16(acl[o:])) != e[0] || uint32(binary.LittleEndian.Uint16(acl[o+2:])) != e[1] || binary.LittleEndian.Uint32(acl[o+4:]) != e[2] {
			return false
		}
	}
	return true
}

func acquireSecretServiceLock(ctx context.Context, conn *dbus.Conn, instance string) bool {
	sum := sha256.Sum256([]byte("fased-secret-service:" + instance))
	name := "org.fased.SecretLock.i" + hex.EncodeToString(sum[:])
	for {
		var reply uint32
		err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.RequestName", 0, name, uint32(dbus.NameFlagDoNotQueue)).Store(&reply)
		if err != nil || reply != uint32(dbus.RequestNameReplyExists) {
			return err == nil && reply == uint32(dbus.RequestNameReplyPrimaryOwner)
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(25 * time.Millisecond):
		}
	}
}
