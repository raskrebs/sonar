package selfupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// TestDownloadChecksTheSha256: an archive that is not the one the release
// published never reaches the binary.
func TestDownloadChecksTheSha256(t *testing.T) {
	body := "pretend this is sonar_darwin_arm64.tar.gz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	sum := sha256.Sum256([]byte(body))
	good := hex.EncodeToString(sum[:])

	path, err := download(srv.URL, strings.ToUpper(good))
	if err != nil {
		t.Fatalf("matching sha256 refused: %v", err)
	}
	os.Remove(path)

	bad := strings.Repeat("0", 64)
	if _, err := download(srv.URL, bad); err == nil || !strings.Contains(err.Error(), "nothing was replaced") {
		t.Errorf("mismatched sha256: err = %v, want a refusal", err)
	}
	if _, err := download(srv.URL, ""); err == nil {
		t.Error("no sha256 at all was accepted")
	}
}
