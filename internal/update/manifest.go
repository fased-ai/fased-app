package update

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/fased-ai/fased-app/internal/httpapi"
)

const MaxDocument = 64 << 10
const MaxArtifact = 256 << 20

type Target struct {
	OS   string `json:"os"`
	Arch string `json:"arch"`
}

func hashOK(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == s
}

func NewProbe() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func SnapshotDigest(kind string, v any) string {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	return digest(append([]byte("fased-update-snapshot:v1:"+kind+"\x00"), b...))
}

// StrictJSON also rejects duplicate names (including escaped aliases), excessive
// nesting, trailing values, invalid UTF-8 and unknown typed fields.
func StrictJSON(b []byte, v any) error {
	return httpapi.StrictJSONBounded(b, v, MaxDocument)
}

// StrictJSONBounded retains StrictJSON's field and ambiguity checks for a state
// schema with its own fixed byte bound. Never derive limit from input or options;
// signed release documents must continue to use StrictJSON and MaxDocument.
func StrictJSONBounded(b []byte, v any, limit int) error {
	return httpapi.StrictJSONBounded(b, v, limit)
}
