package cloud

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ekko-cheung/cv-programer/internal/history"
)

func TestS3Compatibility(t *testing.T) {
	const prefix = "/clipboard/test/"
	var mux sync.Mutex
	objects := map[string][]byte{
		"items/old-id.json": []byte(`{"uuid":"old-id","deleted":false,"kind":"text","category":"code","content":"const x = 2;","hash":"old-hash","created":1234,"source_app":"Editor"}`),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.Lock()
		defer mux.Unlock()
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=test/") {
			t.Errorf("missing expected S3 signing on %s", r.Method)
		}
		if r.URL.Path == "/clipboard" && r.URL.Query().Get("list-type") == "2" {
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprint(w, `<ListBucketResult><IsTruncated>false</IsTruncated>`)
			for key := range objects {
				if strings.HasPrefix(key, "items/") {
					fmt.Fprintf(w, `<Contents><Key>test/%s</Key><ETag>"%s"</ETag></Contents>`, key, key)
				}
			}
			fmt.Fprint(w, "</ListBucketResult>")
			return
		}
		key, ok := strings.CutPrefix(r.URL.Path, prefix)
		if !ok {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodPut:
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			objects[key] = data
			w.Header().Set("ETag", fmt.Sprintf("%q", key))
		case http.MethodGet:
			body, exists := objects[key]
			if !exists {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(body)
		case http.MethodDelete:
			delete(objects, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	store, err := history.Open(t.TempDir())
	must(t, err)
	defer store.Close()

	settings := history.DefaultSettings()
	settings.S3 = history.S3Config{Endpoint: server.URL, Bucket: "clipboard", Prefix: "/test/", AccessKey: "test", PathStyle: true}
	settings.Sync.Categories = []string{"text"}
	must(t, Test(context.Background(), settings.S3, "test-secret"))
	must(t, store.Capture(history.Content{Kind: "text", Text: "Local clipboard history"}, time.Now(), "Local editor"))
	report, err := Run(context.Background(), store, settings, "test-secret")
	must(t, err)
	if report.Uploaded != 1 || report.Downloaded != 1 {
		t.Fatalf("first sync: %+v", report)
	}
	data, err := store.Snapshot(history.Filter{Category: "text"})
	must(t, err)
	must(t, store.Delete(data.Items[0].ID))
	report, err = Run(context.Background(), store, settings, "test-secret")
	must(t, err)
	if report.Deleted != 1 || report.Uploaded+report.Downloaded != 0 {
		t.Fatalf("second sync: %+v", report)
	}
	mux.Lock()
	defer mux.Unlock()
	if len(objects) != 2 {
		t.Fatalf("unexpected S3 object count: %d", len(objects))
	}
	for key, body := range objects {
		if key == "items/old-id.json" {
			continue
		}
		var record history.Upload
		must(t, json.Unmarshal(body, &record))
		if !record.Deleted || key != itemKey(record.UUID) {
			t.Fatalf("incompatible tombstone %s: %s", key, body)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
