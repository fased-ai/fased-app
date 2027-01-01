//go:build !windows

package wallets

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestClusterRecoveryPageRestart(t *testing.T) {
	for _, lostReceipt := range []bool{false, true} {
		name := "page"
		if lostReceipt {
			name = "post"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			socket := filepath.Join(dir, "mock.sock")
			listener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			var posts atomic.Int32
			srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					posts.Add(1)
					if lostReceipt {
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte("{"))
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"rootId": "root", "total": 2, "ids": []string{"one", "two"}, "role": "vault"})
					return
				}
				http.Error(w, "interrupted", http.StatusServiceUnavailable)
			})}
			go srv.Serve(listener)
			defer srv.Close()
			open := func() *Service {
				return &Service{Dir: dir, Backend: func() (custody.Backend, error) { return custody.NewSocketClient(socket) }}
			}
			importCluster := func(s *Service) error {
				_, _, err := s.ImportWalletClusterHDRootRecovery(t.Context(), []byte("{}"), "synthetic", "Restored", 0, "", "")
				return err
			}
			if err := importCluster(open()); err == nil {
				t.Fatal("missing interruption")
			}
			restarted := open()
			if lostReceipt {
				if err := importCluster(restarted); !errors.Is(err, custody.ErrPolicyConflict) || posts.Load() != 1 {
					t.Fatal("unknown POST replay", err, posts.Load())
				}
				return
			}
			rows, err := restarted.ListWalletClusters(t.Context())
			if err != nil || len(rows) != 1 || rows[0].HDRootID != "root" || !rows[0].Frozen || len(rows[0].WalletIDs) != 2 || rows[0].WalletIDs[0] != "one" || rows[0].WalletIDs[1] != "two" || posts.Load() != 1 {
				t.Fatal("committed cluster lost after page failure", rows, err)
			}
		})
	}
}
