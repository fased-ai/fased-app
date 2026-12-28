package localinstall

import (
	"strings"
	"testing"
)

func TestSignerFirstUnit(t *testing.T) {
	m := Manifest{Root: "/home/example/app name", Data: "/home/example/profile", Location: "local", Files: map[string]string{engineName: released076}}
	plain := "ExecStart=" + quote(m.Root+"/fased-app") + " serve --data-dir " + quote(m.Data) + " --listen 127.0.0.1:7331 --require-sandbox\nPrivateUsers=yes\n"
	wrapped, err := rollbackUnit(m, plain, true)
	if err != nil || !strings.Contains(wrapped, "signer-daemon") || !strings.HasSuffix(wrapped, strings.TrimPrefix(plain, "ExecStart=")) {
		t.Fatal(wrapped, err)
	}
	if again, err := rollbackUnit(m, wrapped, true); err != nil || again != wrapped {
		t.Fatal("duplicate wrapper", err)
	}
	if _, err := rollbackUnit(m, "ExecStart=other", true); err == nil {
		t.Fatal("accepted other launcher")
	}
	m.Files[engineName] = "new"
	if restored, err := rollbackUnit(m, wrapped, true); err != nil || restored != plain {
		t.Fatal("upgrade kept legacy launcher", err)
	}
}
