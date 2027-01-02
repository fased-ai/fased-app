package localinstall

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/fased-ai/fased-app/internal/core"
)

// The published amd64 engine starts background reads before its signer.
// Start the signer inside the same service sandbox first. Pass paths as
// positional arguments, never shell source. exec preserves the parent PID.
const released076 = "fe192f8855a3d28e0560ce16fb4c581021b876ce86d7292fe5476be17e619815"
const signerFirst = `vault="$4/signer-vault";
"$1" signer-daemon --data-dir "$4" --require-os-kek --min-owner-password 6 --parent-pid "$$" --socket "$vault/app.sock" --owner-socket "$vault/owner.sock" & pid=$!;
i=0;
while [ ! -S "$vault/owner.sock" ] && kill -0 "$pid" 2>/dev/null && [ "$i" -lt 100 ];
do /bin/sleep .05;
i=$((i+1));
done;
exec "$@" --custody-socket "$vault/app.sock" --custody-owner-socket "$vault/owner.sock"`

func rollbackUnit(m Manifest, unit string, protected bool) (string, error) {
	prefix := "/bin/sh -ec '" + strings.NewReplacer("\n", " ", "$", "$$").Replace(signerFirst) + "' fased-rollback "
	// The signer-first wrapper must run *inside* the generated namespace.
	// Match the complete sandbox argv, including both data path arguments.
	p := Paths{Root: m.Root, Data: m.Data}
	entry := "ExecStart="
	bubble := entry + strings.Join(bubblewrapArgs(p), " ") + " "
	if strings.Contains(unit, bubble) {
		entry = bubble
	}
	plain := strings.Replace(unit, entry+prefix, entry, 1)
	if !protected || m.Files[engineName] != released076 || m.Location == "remote" || m.ProviderFixture {
		return plain, nil
	}
	launch := entry + quote(filepath.Join(m.Root, engineName)) + " serve --data-dir " + quote(m.Data) + " --listen "
	if strings.Count(plain, "ExecStart=") != 1 || !(strings.Contains(plain, "\n"+launch) || strings.HasPrefix(plain, launch)) {
		return "", errors.New("unsupported protected 0.7.6 service launcher")
	}
	if entry == bubble {
		expected, err := linuxDefinition(p, Options{Listen: m.Listen, Location: m.Location, PublicOrigin: m.PublicOrigin}, true)
		if err != nil || string(expected) != plain {
			return "", errors.New("unexpected protected Bubblewrap service definition")
		}
	}
	return strings.Replace(plain, entry, entry+prefix, 1), nil
}

// Use the same read-only plan before stopping the service and again under
// install.lock when recording the actual swap.
func planSwapUnit(m Manifest) ([]byte, string, error) {
	path := filepath.Join(m.Root, definitionName)
	b, err := core.ReadPrivateFile(path)
	if err != nil {
		return nil, "", err
	}
	// Bind the bytes used for the rewrite to the verified installation.
	previous := bytesDigest(b)
	if previous != m.Files[definitionName] {
		return nil, "", errors.New("installed service changed before swap receipt")
	}
	protected, err := ProtectedLocalSigner(m.Data)
	if err != nil {
		return nil, "", err
	}
	unit, err := rollbackUnit(m, string(b), protected)
	return b, unit, err
}

func writeSwapReceipt(m Manifest) error {
	b, unit, err := planSwapUnit(m)
	if err != nil {
		return err
	}
	path := filepath.Join(m.Root, definitionName)
	previous := m.Files[definitionName]
	receipt := filepath.Join(m.Root, "install.json")
	if unit == string(b) {
		return core.WritePrivateJSON(receipt, m)
	}
	hash := bytesDigest([]byte(unit))
	if err = writeNew(path, strings.NewReader(unit), 0600, hash); err != nil {
		return err
	}
	m.Files[definitionName] = hash
	if err = core.WritePrivateJSON(receipt, m); err != nil {
		return errors.Join(err, writeNew(path, strings.NewReader(string(b)), 0600, previous))
	}
	return nil
}
