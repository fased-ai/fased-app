package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/quantlab"
)

func TestStudioRevisionHTTP(t *testing.T) {
	const origin = "http://127.0.0.1:7557"
	s := fixtureStore(t)
	s.providerFixture = true
	h, err := NewHTTPHandler(s, origin, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string, want int) quantlab.ScriptRecord {
		t.Helper()
		r := httptest.NewRequest(method, origin+"/api/v1/lab/scripts"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:48100"
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Origin", origin)
		r.Header.Set("X-CSRF-Token", csrfToken(token))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d", method, path, w.Code, want)
		}
		var rec quantlab.ScriptRecord
		if want == http.StatusOK && method != http.MethodDelete {
			if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil || rec.ID != "sample" || rec.Revision == "" {
				t.Fatal("missing script identity", err)
			}
		}
		return rec
	}
	save := func(name string) quantlab.ScriptRecord {
		body, err := json.Marshal(quantlab.ScriptInput{ID: "sample", Name: name, Source: `plot("x", close);`})
		if err != nil {
			t.Fatal(err)
		}
		return call(http.MethodPut, "", string(body), 200)
	}
	first, second := save("Original"), save("Updated")
	const restore = "/sample/versions/1/restore"
	for _, suffix := range []string{
		"?expectedRevision=" + first.Revision,
		"?expectedRevision=", "?expectedRevision=%20", "?expectedRevision=%zz", "?expectedRevision=0",
		"?expectedRevision=" + second.Revision + "&expectedRevision=" + second.Revision,
		"?ExpectedRevision=" + second.Revision,
	} {
		call(http.MethodPost, restore+suffix, "{}", 400)
		call(http.MethodDelete, "/sample"+suffix, "", 400)
	}
	call(http.MethodPost, restore, `{"expectedRevision":""}`, 400)
	call(http.MethodDelete, "/sample", `{"expectedRevision":"stale"}`, 400)
	call(http.MethodPost, restore+"?expectedRevision="+second.Revision, `{"expectedRevision":"stale"}`, 400)
	lab, err := s.quantLabService()
	if err != nil {
		t.Fatal(err)
	}
	if current, ok, err := lab.GetScript(t.Context(), "sample"); err != nil || !ok || current.Revision != second.Revision || current.Name != "Updated" {
		t.Fatal("invalid precondition changed script", err)
	}
	restored := call(http.MethodPost, restore+"?expectedRevision="+second.Revision, "{}", 200)
	if restored.Name != "Original" || restored.Revision == second.Revision {
		t.Fatal("restore did not advance version")
	}
	call(http.MethodDelete, "/sample?expectedRevision="+second.Revision, "", 400)
	call(http.MethodDelete, "/sample?expectedRevision="+restored.Revision, "", 200)
	if _, ok, err := lab.GetScript(t.Context(), "sample"); err != nil || ok {
		t.Fatal("expected deletion", err)
	}
	save("Legacy")
	call(http.MethodPost, restore, "{}", 200)
	call(http.MethodDelete, "/sample", "", 200)
}
