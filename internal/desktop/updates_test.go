package desktop

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vivaui/viva/update"

	"github.com/ekko-cheung/cv-programer/internal/history"
)

func TestFindSignedUpdate(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	const archive = "release artifact"
	var body []byte
	var signature string
	mux := http.NewServeMux()
	mux.HandleFunc("/latest.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	})
	mux.HandleFunc("/latest.json.sig", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, signature)
	})
	mux.HandleFunc("/archive.zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, archive)
	})
	mux.HandleFunc("/installer.exe", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "tampered content")
	})
	server := httptest.NewTLSServer(mux)
	defer server.Close()

	feed := update.Feed{
		Schema: update.SchemaVersion, App: history.AppID, Channel: "stable",
		Latest: update.Release{
			Version: "0.1.10", Date: time.Now(),
			Assets: []update.Asset{
				{OS: "darwin", Arch: "arm64", Format: update.FormatZIP, URL: server.URL + "/archive.zip",
					Size: int64(len(archive)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(archive)))},
				{OS: "windows", Arch: "amd64", Format: update.FormatNSIS, URL: server.URL + "/installer.exe",
					Size: int64(len(archive)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(archive)))},
			},
		},
	}
	body, err = json.Marshal(feed)
	if err != nil {
		t.Fatal(err)
	}
	signature, err = update.Sign(body, private)
	if err != nil {
		t.Fatal(err)
	}

	config := update.Config{
		FeedURL: server.URL + "/latest.json", HTTP: server.Client(),
		PublicKeys: []ed25519.PublicKey{public}, Current: "0.1.9", App: history.AppID, Channel: "stable",
	}
	client, err := update.New(config)
	if err != nil {
		t.Fatal(err)
	}
	mac, err := findUpdate(t.Context(), client, "darwin", "arm64")
	if err != nil || mac == nil || mac.version != "0.1.10" || mac.asset.Format != update.FormatZIP {
		t.Fatalf("macOS update = %+v, %v", mac, err)
	}
	if _, err := client.Download(t.Context(), mac.asset, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	windows, err := findUpdate(t.Context(), client, "windows", "amd64")
	if err != nil || windows == nil || windows.asset.Format != update.FormatNSIS {
		t.Fatalf("Windows update = %+v, %v", windows, err)
	}
	if _, err := client.Download(t.Context(), windows.asset, t.TempDir(), nil); !errors.Is(err, update.ErrChecksum) {
		t.Fatalf("tampered download error = %v", err)
	}
	if _, err := findUpdate(t.Context(), client, "darwin", "amd64"); err == nil {
		t.Fatal("missing platform asset was accepted")
	}

	config.Current = "0.1.10"
	current, err := update.New(config)
	if err != nil {
		t.Fatal(err)
	}
	if next, err := findUpdate(t.Context(), current, "darwin", "arm64"); err != nil || next != nil {
		t.Fatalf("already current: %+v, %v", next, err)
	}

	wrongPublic, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	config.PublicKeys = []ed25519.PublicKey{wrongPublic}
	untrusted, err := update.New(config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := findUpdate(t.Context(), untrusted, "darwin", "arm64"); !errors.Is(err, update.ErrSignature) {
		t.Fatalf("untrusted feed error = %v", err)
	}
}
