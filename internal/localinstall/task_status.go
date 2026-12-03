package localinstall

import (
	"bytes"
	"encoding/csv"
	"strings"
)

// parseWindowsTaskCSVRunning reports whether `schtasks /Query /FO CSV /NH` output
// shows any matching scheduled task entry still in the "Running" state.
func parseWindowsTaskCSVRunning(raw []byte) bool {
	cleaned := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(cleaned) == 0 {
		return false
	}
	r := csv.NewReader(bytes.NewReader(cleaned))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return false
	}
	for _, row := range rows {
		if len(row) >= 3 && strings.EqualFold(strings.TrimSpace(row[2]), "Running") {
			return true
		}
	}
	return false
}
