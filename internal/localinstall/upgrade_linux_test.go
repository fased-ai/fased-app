package localinstall

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
)

func TestStoppedUpgradeRollback(t *testing.T) {
	for _, scenario := range []string{"start refused", "data changed", "backup changed"} {
		t.Run(scenario, func(t *testing.T) {
			root, data := t.TempDir(), t.TempDir()
			if err := os.Chmod(root, 0700); err != nil {
				t.Fatal(err)
			}
			put := func(dir, name, value string) string {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
				return bytesDigest([]byte(value))
			}
			prior := Manifest{Schema: 1, Phase: "ready", Root: root, Data: data, Version: "0.7.6", Files: map[string]string{engineName: put(root, engineName, "old"), definitionName: put(root, definitionName, "old service")}}
			put(data, "ledger", "original")
			state, err := profileDigests(data)
			if err != nil {
				t.Fatal(err)
			}
			u := legacyUpgrade{prior: prior, state: state, dir: filepath.Join(root, ".rollback-076")}
			if err = u.stage(); err != nil {
				t.Fatal(err)
			}
			if st, e := os.Stat(filepath.Join(u.dir, engineName)); e != nil || st.Mode().Perm() != 0600 {
				t.Fatal("backup executable or missing")
			}
			u.next = map[string]string{engineName: put(root, engineName, "new"), definitionName: put(root, definitionName, "new service"), desktopName: put(root, desktopName, "new desktop")}
			if scenario == "data changed" {
				put(data, "ledger", "new activity")
			}
			if scenario == "backup changed" {
				put(u.dir, engineName, "unverified")
			}
			err = u.restore()
			if scenario != "start refused" {
				if err == nil {
					t.Fatal("unexpected downgrade")
				}
				if h, _ := digest(filepath.Join(root, engineName)); h != u.next[engineName] {
					t.Fatal("replaced candidate")
				}
				if scenario == "data changed" {
					if b, _ := os.ReadFile(filepath.Join(data, "ledger")); string(b) != "new activity" {
						t.Fatal("lost new activity")
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := Load(Paths{Root: root, Data: data})
			if err != nil || got.Version != prior.Version || got.Phase != "ready" || verify(got) != nil || !sameFiles(got.Files, prior.Files) {
				t.Fatal("prior receipt or files lost", err)
			}
			if _, err = os.Stat(filepath.Join(root, desktopName)); !os.IsNotExist(err) {
				t.Fatal("candidate desktop retained")
			}
		})
	}
}

func TestAbandonedActivationRefused(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	p := Paths{Root: root, Data: t.TempDir()}
	m := Manifest{Root: p.Root, Data: p.Data, Location: "local", Schema: 1, Phase: "activating", Version: core.Version, Files: map[string]string{}}
	for _, name := range []string{engineName, definitionName} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		m.Files[name] = bytesDigest([]byte(name))
	}
	if err := core.WritePrivateJSON(filepath.Join(root, "install.json"), m); err != nil {
		t.Fatal(err)
	}
	if err := checkProviderFixture(p, false, filepath.Join(root, engineName)); err == nil {
		t.Fatal("abandoned activation admitted")
	}
}

func TestColdUpgradeIdentity(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "core.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE instance(id INTEGER PRIMARY KEY, instance_id TEXT); INSERT INTO instance VALUES(1,'prior')"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	var prior *core.InstanceLock
	err = coldPair(Manifest{Data: dir}, func(lock *core.InstanceLock) error {
		prior = lock
		got, err := lock.ColdUpgradeIdentity(t.Context())
		if err != nil || got != bytesDigest([]byte("core.sqlite\x00prior")) {
			t.Fatalf("wrong cold identity %q: %v", got, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "agents.sqlite-wal"), []byte("missing database"), 0600); err != nil {
			return err
		}
		if _, err := lock.ColdUpgradeIdentity(t.Context()); err == nil {
			t.Fatal("accepted orphan financial WAL")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prior.ColdUpgradeIdentity(t.Context()); err == nil {
		t.Fatal("accepted released lock")
	}
}
