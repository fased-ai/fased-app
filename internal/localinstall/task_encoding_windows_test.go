package localinstall

import (
	"encoding/xml"
	"testing"
)

func TestWindowsTaskEncodingAndQueryIdentity(t *testing.T) {
	x := `<?xml version="1.0" encoding="UTF-8"?><Task><Principals><Principal><UserId>S-1-fixture</UserId><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals><Actions><Exec><Command>C:\Users\owner\Fased 测试\fased-app.exe</Command><Arguments>serve --data-dir "C:\state space"</Arguments></Exec></Actions></Task>`
	var want taskXML
	if e := xml.Unmarshal([]byte(x), &want); e != nil {
		t.Fatal(e)
	}
	encoded := encodeTaskXML(x)
	if encoded[0] != 255 || encoded[1] != 254 {
		t.Fatal("missing Unicode byte-order mark")
	}
	for _, b := range [][]byte{encoded, encoded[2:], []byte(`<?xml version="1.0" encoding="UTF-16"?>` + x[len(`<?xml version="1.0" encoding="UTF-8"?>`):])} {
		var got taskXML
		if e := xml.Unmarshal(decodeTaskXML(b), &got); e != nil {
			t.Fatal(e)
		}
		if got.Principals != want.Principals || got.Actions.Exec[0] != want.Actions.Exec[0] {
			t.Fatal("Unicode identity changed")
		}
	}
}

func TestWindowsTaskLogonTriggerIdentity(t *testing.T) {
	parse := func(trigger string) taskXML {
		t.Helper()
		var task taskXML
		if err := xml.Unmarshal([]byte("<Task><Triggers>"+trigger+"</Triggers></Task>"), &task); err != nil {
			t.Fatal(err)
		}
		return task
	}
	want := parse("<LogonTrigger><Enabled>true</Enabled><UserId>S-1-5-21-1</UserId></LogonTrigger>")
	if match, err := compareTasks(parse("<LogonTrigger><UserId>S-1-5-21-1</UserId></LogonTrigger>"), want); err != nil || !match.logon {
		t.Fatal("omitted Enabled must use the scheduler default")
	}
	for name, trigger := range map[string]string{
		"absent":         "",
		"disabled":       "<LogonTrigger><Enabled>false</Enabled><UserId>S-1-5-21-1</UserId></LogonTrigger>",
		"different user": "<LogonTrigger><Enabled>true</Enabled><UserId>S-1-5-21-2</UserId></LogonTrigger>",
	} {
		if match, err := compareTasks(parse(trigger), want); err != nil || !match.command || !match.owned || match.logon {
			t.Errorf("logon trigger %s incorrectly matched", name)
		}
	}
}
