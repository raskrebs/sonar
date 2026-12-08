package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// TestDownloadChecksTheSha256: an archive that is not the one the release
// published never reaches the binary, and leaves no file behind.
func TestDownloadChecksTheSha256(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	body := "pretend this is sonar_darwin_arm64.tar.gz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256([]byte(body))
	good := hex.EncodeToString(sum[:])

	for _, tc := range []struct {
		name, sum, wantErr string
	}{
		{name: "matching, in either case", sum: strings.ToUpper(good)},
		{name: "mismatched", sum: strings.Repeat("0", 64), wantErr: "nothing was replaced"},
		{name: "none published", sum: "", wantErr: "no sha256"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, err := download(context.Background(), srv.URL, tc.sum)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				os.Remove(path)
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
			if left, _ := os.ReadDir(os.TempDir()); len(left) != 0 {
				t.Errorf("a refused download left %d file(s) behind", len(left))
			}
		})
	}
}
