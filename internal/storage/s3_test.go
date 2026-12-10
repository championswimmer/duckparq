package storage

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/championswimmer/duckparq/internal/config"
)

func TestValidateS3ConfigAndConstructor(t *testing.T) {
	if err := ValidateS3Config(config.S3Config{}); err == nil {
		t.Fatal("expected error for empty S3Config")
	}
	if err := ValidateS3Config(config.S3Config{Bucket: "b"}); err == nil {
		t.Fatal("expected error for missing credentials")
	}
	if _, err := NewS3ObjectStore(config.S3Config{Bucket: "b"}); err == nil {
		t.Fatal("expected NewS3ObjectStore to reject invalid config")
	}
	if err := ValidateS3Config(config.S3Config{Bucket: "   ", AccessKeyID: "ak", SecretAccessKey: "sk"}); err == nil {
		t.Fatal("expected error for whitespace-only bucket")
	}

	awsStore, err := NewS3ObjectStore(config.S3Config{
		Bucket:          "prod-bucket",
		Region:          "us-east-1",
		AccessKeyID:     "ak",
		SecretAccessKey: "sk",
		ForcePathStyle:  false,
	})
	if err != nil {
		t.Fatalf("NewS3ObjectStore(AWS default): %v", err)
	}
	if awsStore.client.Options().UsePathStyle {
		t.Fatal("expected UsePathStyle=false for virtual-hosted AWS/Tigris/R2 config")
	}
	if awsStore.client.Options().BaseEndpoint != nil {
		t.Fatalf("expected nil BaseEndpoint when Endpoint is empty, got %v", *awsStore.client.Options().BaseEndpoint)
	}
}

func TestS3ObjectStorePutListDelete(t *testing.T) {
	var (
		mu      sync.Mutex
		objects = make(map[string][]byte)
		authHdr string
		putCT   string
		putLen  string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		authHdr = r.Header.Get("Authorization")
		// Verify path-style addressing: /<bucket> or /<bucket>/<key>
		if !strings.HasPrefix(r.URL.Path, "/test-bucket") {
			http.Error(w, "expected path-style bucket", http.StatusBadRequest)
			return
		}
		key := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/test-bucket"), "/")

		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			putCT = r.Header.Get("Content-Type")
			putLen = r.Header.Get("Content-Length")
			objects[key] = body
			w.WriteHeader(http.StatusOK)

		case http.MethodGet:
			if r.URL.Query().Get("list-type") != "2" {
				data, ok := objects[key]
				if !ok {
					http.Error(w, "not found", http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Type", "application/vnd.apache.parquet")
				_, _ = w.Write(data)
				return
			}
			token := r.URL.Query().Get("continuation-token")
			w.Header().Set("Content-Type", "application/xml")
			if token == "" {
				fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>test-bucket</Name>
  <Prefix>%s</Prefix>
  <IsTruncated>true</IsTruncated>
  <NextContinuationToken>page2</NextContinuationToken>
  <Contents><Key>telemetry/traces/a.parquet</Key><Size>%d</Size></Contents>
</ListBucketResult>`, r.URL.Query().Get("prefix"), len(objects["telemetry/traces/a.parquet"]))
				return
			}
			fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>test-bucket</Name>
  <Prefix>%s</Prefix>
  <IsTruncated>false</IsTruncated>
  <Contents><Key>telemetry/traces/b.parquet</Key><Size>12</Size></Contents>
</ListBucketResult>`, r.URL.Query().Get("prefix"))

		case http.MethodDelete:
			delete(objects, key)
			w.WriteHeader(http.StatusNoContent)

		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	store, err := NewS3ObjectStore(config.S3Config{
		Endpoint:        srv.URL,
		Bucket:          "test-bucket",
		Region:          "", // Should default to "auto"
		AccessKeyID:     "test-ak",
		SecretAccessKey: "test-sk",
		ForcePathStyle:  true,
	})
	if err != nil {
		t.Fatalf("NewS3ObjectStore(): %v", err)
	}

	payload := []byte("PAR1-test-payload")
	key := "telemetry/traces/a.parquet"
	if err := store.PutObject(t.Context(), key, bytes.NewReader(payload), int64(len(payload))); err != nil {
		t.Fatalf("PutObject(): %v", err)
	}

	mu.Lock()
	gotBody := objects[key]
	gotAuth := authHdr
	gotCT := putCT
	gotLen := putLen
	mu.Unlock()

	if !bytes.Equal(gotBody, payload) {
		t.Fatalf("uploaded body = %q, want %q", gotBody, payload)
	}
	if !strings.Contains(gotAuth, "/auto/s3/aws4_request") {
		t.Fatalf("expected SigV4 credential scope with default region 'auto', got %q", gotAuth)
	}
	if gotCT != "application/vnd.apache.parquet" {
		t.Fatalf("Content-Type = %q, want application/vnd.apache.parquet", gotCT)
	}
	if gotLen != fmt.Sprintf("%d", len(payload)) {
		t.Fatalf("Content-Length = %q, want %d", gotLen, len(payload))
	}

	reader, err := store.GetObject(t.Context(), key)
	if err != nil {
		t.Fatalf("GetObject(): %v", err)
	}
	gotGet, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil {
		t.Fatalf("read GetObject body: %v", err)
	}
	if !bytes.Equal(gotGet, payload) {
		t.Fatalf("GetObject() body = %q, want %q", gotGet, payload)
	}

	listed, err := store.ListObjects(t.Context(), "telemetry/")
	if err != nil {
		t.Fatalf("ListObjects(): %v", err)
	}
	if len(listed) != 2 || listed[0].Key != "telemetry/traces/a.parquet" || listed[1].Key != "telemetry/traces/b.parquet" {
		t.Fatalf("unexpected ListObjects result: %+v", listed)
	}

	if err := store.DeleteObject(t.Context(), key); err != nil {
		t.Fatalf("DeleteObject(): %v", err)
	}
	mu.Lock()
	_, exists := objects[key]
	mu.Unlock()
	if exists {
		t.Fatalf("expected %q deleted", key)
	}
}
