package core

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestHistoricalAdmission(t *testing.T) {
	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	post := func(body, auth, key string) int {
		r := doV2JSONRequest(t, "POST", ts.URL+"/api/v1/lab/historical", ts.URL, auth, key, body, "application/json")
		defer r.Body.Close()
		return r.StatusCode
	}
	body := `{"date":"2026-07-01","mode":"reference"}`
	if post(body, "", "") != 401 || post(body, token, "") == 200 {
		t.Fatal("unprotected historical request")
	}
	dir := filepath.Join(s.dir, "historical-btc", "2026-07-01")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trades.gz"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{body,
		`{"from":"2026-07-01T00:00","through":"2026-06-01T23:59","mode":"reference"}`,
		`{"date":"2026-07-01","from":"2026-07-01T00:00","through":"2026-07-01T23:59","mode":"reference"}`,
		`{"from":"2026-02-30T00:00","through":"2026-07-01T00:00","mode":"reference"}`,
		`{"date":"../","mode":"reference"}`, `{"date":"2026-06-01","mode":"reference","source":"foo"}`, `{"date":"2026-06-01","mode":"other"}`} {
		if post(bad, token, csrf) != 400 {
			t.Fatal("invalid replay accepted")
		}
	}
}

// The saved CSV was produced independently by the trade service on 9dba503.
func TestHistoricalPaperComparison(t *testing.T) {
	root := os.Getenv("FASED_BTC_HISTORY")
	if root == "" {
		t.Skip("requires verified market history and Paper comparison")
	}
	s := fixtureStore(t)
	if err := os.Symlink(root, filepath.Join(s.dir, "historical-btc")); err != nil {
		t.Fatal(err)
	}
	ts, token, csrf := startV2HTTPTestServer(t, s)
	run := func(body string) quantlab.HistoricalResult {
		t.Helper()
		r := doV2JSONRequest(t, "POST", ts.URL+"/api/v1/lab/historical", ts.URL, token, csrf, body, "application/json")
		defer r.Body.Close()
		var out quantlab.HistoricalResult
		if r.StatusCode != 200 || json.NewDecoder(r.Body).Decode(&out) != nil {
			t.Fatalf("historical response %d", r.StatusCode)
		}
		return out
	}
	f, err := os.Open(filepath.Join(root, "results.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	csvRows, err := csv.NewReader(f).ReadAll()
	if err != nil || len(csvRows) != 49 {
		t.Fatal("missing Paper observations")
	}
	for _, date := range []string{"2026-07-01", "2026-06-01"} {
		out := run(fmt.Sprintf(`{"date":%q,"mode":"reference"}`, date))
		if len(out.Rows) != 24 {
			t.Fatal("missing trials")
		}
		matched := 0
		for _, v := range csvRows[1:] {
			if v[0] != date {
				continue
			}
			h, err := strconv.Atoi(v[1][:2])
			if err != nil {
				t.Fatal(err)
			}
			i := h
			if v[2] == "short" {
				i++
			}
			row := out.Rows[i]
			if row.Side != v[2] || row.Time%86400 != int64(h*3600+2700) {
				t.Fatal("wrong side or clock")
			}
			if v[3] != "included" {
				if row.Excluded != v[3] {
					t.Fatal("missing exclusion")
				}
				continue
			}
			matched++
			for k, value := range map[int]float64{5: row.Candle, 8: row.Net, 10: float64(row.Levels), 11: row.Funding} {
				n, err := strconv.ParseFloat(v[k], 64)
				if err != nil || math.Abs(n-value) > 3e-6 || row.Exit != v[6] || row.Excluded != "" {
					t.Fatalf("mismatch %s %d %d %+v", date, i, k, row)
				}
			}
		}
		if out.Matched != matched {
			t.Fatal("coverage mismatch")
		}
		t.Log(date, matched, out.Candle, out.Net)
	}
	window := run(`{"from":"2026-06-01T22:45","through":"2026-07-01T00:45","mode":"reference"}`)
	if window.Days != 31 || len(window.Dates) != 2 || window.Samples != 2 || len(window.Rows) != 4 || window.Rows[2].Time-window.Rows[0].Time != 29*86400+7200 {
		t.Fatal("entry range not inclusive")
	}
	entries := run(`{"date":"2026-07-01","mode":"entries","source":"strategy({long: close > 0});"}`)
	if len(entries.Rows) != 12 || entries.Matched != 11 || math.Abs(entries.Net+15.664769) > 0.00001 {
		t.Fatalf("wrong editor entry study %d/%d %g", entries.Matched, len(entries.Rows), entries.Net)
	}
}
