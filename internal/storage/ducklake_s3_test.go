package storage

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/config"
	"github.com/championswimmer/duckparq/internal/ingest"
)

type s3StoredObject struct {
	data         []byte
	etag         string
	lastModified time.Time
	contentType  string
}

type s3AccessEvent struct {
	Method string
	Key    string
	Query  string
	Range  string
	Bytes  int
}

type mockS3MultipartUpload struct {
	key   string
	parts map[int][]byte
}

// mockS3Server is a thread-safe in-process S3-compatible HTTP server supporting
// path-style PUT, multipart upload, GET (including Range / 206 Partial Content),
// HEAD, DELETE, batch POST ?delete, and GET ?list-type=2 / GET /<bucket> list.
type mockS3Server struct {
	srv    *httptest.Server
	bucket string

	listCalls          atomic.Int64
	getCalls           atomic.Int64
	headCalls          atomic.Int64
	putCalls           atomic.Int64
	deleteCalls        atomic.Int64
	getBytes           atomic.Int64
	putBytes           atomic.Int64
	multipartInitiates atomic.Int64
	multipartParts     atomic.Int64
	multipartPartBytes atomic.Int64
	multipartCompletes atomic.Int64
	multipartAborts    atomic.Int64
	latency            atomic.Int64

	mu        sync.Mutex
	objects   map[string]s3StoredObject
	uploads   map[string]*mockS3MultipartUpload
	uploadSeq int
	accessLog []s3AccessEvent
}

func newMockS3Server(t testing.TB, bucket string) *mockS3Server {
	t.Helper()
	m := &mockS3Server{
		bucket:  bucket,
		objects: make(map[string]s3StoredObject),
		uploads: make(map[string]*mockS3MultipartUpload),
	}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockS3Server) s3Config(prefix string) config.S3Config {
	return config.S3Config{
		Endpoint:        m.srv.URL,
		Bucket:          m.bucket,
		Region:          "us-east-1",
		AccessKeyID:     "test-access-key",
		SecretAccessKey: "test-secret-key",
		Prefix:          prefix,
		ForcePathStyle:  true,
	}
}

func (m *mockS3Server) resetCounters() {
	m.listCalls.Store(0)
	m.getCalls.Store(0)
	m.headCalls.Store(0)
	m.putCalls.Store(0)
	m.deleteCalls.Store(0)
	m.getBytes.Store(0)
	m.putBytes.Store(0)
	m.multipartInitiates.Store(0)
	m.multipartParts.Store(0)
	m.multipartPartBytes.Store(0)
	m.multipartCompletes.Store(0)
	m.multipartAborts.Store(0)
	m.mu.Lock()
	m.accessLog = nil
	m.mu.Unlock()
}

func (m *mockS3Server) accessedKeys(method string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, ev := range m.accessLog {
		if method == "" || ev.Method == method {
			out = append(out, ev.Key)
		}
	}
	return out
}

func (m *mockS3Server) uniqueAccessedKeys(method string) []string {
	keys := m.accessedKeys(method)
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		seen[key] = struct{}{}
	}
	unique := slices.Collect(maps.Keys(seen))
	slices.Sort(unique)
	return unique
}

type mockS3Counters struct {
	GET                int64
	UniqueGET          int
	GETBytes           int64
	HEAD               int64
	LIST               int64
	UniqueListPrefixes int
	PUT                int64
	PUTBytes           int64
	Multipart          int64
	MultipartBytes     int64
	MultipartInitiates int64
	MultipartParts     int64
	MultipartCompletes int64
	MultipartAborts    int64
}

func (m *mockS3Server) counters() mockS3Counters {
	return mockS3Counters{
		GET:                m.getCalls.Load(),
		UniqueGET:          len(m.uniqueAccessedKeys(http.MethodGet)),
		GETBytes:           m.getBytes.Load(),
		HEAD:               m.headCalls.Load(),
		LIST:               m.listCalls.Load(),
		UniqueListPrefixes: len(m.uniqueAccessedKeys("LIST")),
		PUT:                m.putCalls.Load(),
		PUTBytes:           m.putBytes.Load(),
		Multipart: m.multipartInitiates.Load() + m.multipartParts.Load() +
			m.multipartCompletes.Load() + m.multipartAborts.Load(),
		MultipartBytes:     m.multipartPartBytes.Load(),
		MultipartInitiates: m.multipartInitiates.Load(),
		MultipartParts:     m.multipartParts.Load(),
		MultipartCompletes: m.multipartCompletes.Load(),
		MultipartAborts:    m.multipartAborts.Load(),
	}
}

func (m *mockS3Server) setLatency(latency time.Duration) {
	m.latency.Store(int64(latency))
}

func (m *mockS3Server) keys(prefix string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for k := range m.objects {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func (m *mockS3Server) getObjectBytes(key string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[key]
	if !ok {
		return nil, false
	}
	return slices.Clone(obj.data), true
}

func (m *mockS3Server) recordAccess(method, key, rawQuery, rangeHdr string, bytes int) {
	m.mu.Lock()
	m.accessLog = append(m.accessLog, s3AccessEvent{
		Method: method,
		Key:    key,
		Query:  rawQuery,
		Range:  rangeHdr,
		Bytes:  bytes,
	})
	m.mu.Unlock()
}

func (m *mockS3Server) handle(w http.ResponseWriter, r *http.Request) {
	if latency := time.Duration(m.latency.Load()); latency > 0 {
		time.Sleep(latency)
	}
	bucketPrefix := "/" + m.bucket
	if r.URL.Path != bucketPrefix && !strings.HasPrefix(r.URL.Path, bucketPrefix+"/") {
		writeS3Error(w, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist", "")
		return
	}
	key := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, bucketPrefix), "/")
	q := r.URL.Query()

	switch r.Method {
	case http.MethodGet:
		if key == "" || q.Has("list-type") || q.Has("prefix") || q.Has("delimiter") || q.Has("continuation-token") || q.Has("marker") {
			m.handleList(w, r)
			return
		}
		m.handleGet(w, r, key)

	case http.MethodHead:
		if key == "" {
			w.WriteHeader(http.StatusOK)
			return
		}
		m.handleHead(w, r, key)

	case http.MethodPut:
		if uploadID := q.Get("uploadId"); uploadID != "" {
			m.handleUploadPart(w, r, key, uploadID, q.Get("partNumber"))
			return
		}
		m.handlePut(w, r, key)

	case http.MethodPost:
		if key == "" && q.Has("delete") {
			m.handleBatchDelete(w, r)
			return
		}
		if q.Has("uploads") {
			m.handleInitiateMultipart(w, key)
			return
		}
		if uploadID := q.Get("uploadId"); uploadID != "" {
			m.handleCompleteMultipart(w, r, key, uploadID)
			return
		}
		writeS3Error(w, http.StatusBadRequest, "InvalidRequest", "unsupported POST operation", key)

	case http.MethodDelete:
		if uploadID := q.Get("uploadId"); uploadID != "" {
			m.multipartAborts.Add(1)
			m.recordAccess("MULTIPART_ABORT", key, r.URL.RawQuery, "", 0)
			m.mu.Lock()
			delete(m.uploads, uploadID)
			m.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		m.handleDelete(w, r, key)

	default:
		writeS3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed", key)
	}
}

func (m *mockS3Server) handlePut(w http.ResponseWriter, r *http.Request, key string) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeS3Error(w, http.StatusBadRequest, "IncompleteBody", err.Error(), key)
		return
	}
	m.putCalls.Add(1)
	m.putBytes.Add(int64(len(body)))
	m.recordAccess(http.MethodPut, key, r.URL.RawQuery, "", len(body))

	etag := storeETag(body)
	ct := r.Header.Get("Content-Type")
	if ct == "" {
		ct = inferS3ContentType(key)
	}

	m.mu.Lock()
	m.objects[key] = s3StoredObject{
		data:         body,
		etag:         etag,
		lastModified: time.Now().UTC(),
		contentType:  ct,
	}
	m.mu.Unlock()

	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusOK)
}

func (m *mockS3Server) handleHead(w http.ResponseWriter, r *http.Request, key string) {
	m.headCalls.Add(1)
	m.recordAccess(http.MethodHead, key, r.URL.RawQuery, "", 0)

	m.mu.Lock()
	obj, ok := m.objects[key]
	m.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", obj.contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
	w.Header().Set("ETag", obj.etag)
	w.Header().Set("Last-Modified", obj.lastModified.UTC().Format(http.TimeFormat))
	w.Header().Set("Accept-Ranges", "bytes")
	w.WriteHeader(http.StatusOK)
}

func (m *mockS3Server) handleGet(w http.ResponseWriter, r *http.Request, key string) {
	m.getCalls.Add(1)
	rangeHdr := r.Header.Get("Range")

	m.mu.Lock()
	obj, ok := m.objects[key]
	m.mu.Unlock()
	if !ok {
		m.recordAccess(http.MethodGet, key, r.URL.RawQuery, rangeHdr, 0)
		writeS3Error(w, http.StatusNotFound, "NoSuchKey", "The specified key does not exist.", key)
		return
	}

	w.Header().Set("Content-Type", obj.contentType)
	w.Header().Set("ETag", obj.etag)
	w.Header().Set("Last-Modified", obj.lastModified.UTC().Format(http.TimeFormat))
	w.Header().Set("Accept-Ranges", "bytes")

	if rangeHdr != "" {
		start, end, ok := parseByteRange(rangeHdr, len(obj.data))
		if !ok {
			m.recordAccess(http.MethodGet, key, r.URL.RawQuery, rangeHdr, 0)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(obj.data)))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		slice := obj.data[start : end+1]
		m.getBytes.Add(int64(len(slice)))
		m.recordAccess(http.MethodGet, key, r.URL.RawQuery, rangeHdr, len(slice))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(obj.data)))
		w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(slice)
		return
	}

	w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
	m.getBytes.Add(int64(len(obj.data)))
	m.recordAccess(http.MethodGet, key, r.URL.RawQuery, rangeHdr, len(obj.data))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(obj.data)
}

func (m *mockS3Server) handleDelete(w http.ResponseWriter, r *http.Request, key string) {
	m.deleteCalls.Add(1)
	m.recordAccess(http.MethodDelete, key, r.URL.RawQuery, "", 0)

	m.mu.Lock()
	delete(m.objects, key)
	m.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (m *mockS3Server) handleBatchDelete(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeS3Error(w, http.StatusBadRequest, "MalformedXML", err.Error(), "")
		return
	}
	var req struct {
		Objects []struct {
			Key string `xml:"Key"`
		} `xml:"Object"`
	}
	if err := xml.Unmarshal(body, &req); err != nil {
		writeS3Error(w, http.StatusBadRequest, "MalformedXML", err.Error(), "")
		return
	}

	m.deleteCalls.Add(1)
	type deletedEntry struct {
		Key string `xml:"Key"`
	}
	var resp struct {
		XMLName xml.Name       `xml:"DeleteResult"`
		Xmlns   string         `xml:"xmlns,attr"`
		Deleted []deletedEntry `xml:"Deleted"`
	}
	resp.Xmlns = "http://s3.amazonaws.com/doc/2006-03-01/"

	m.mu.Lock()
	for _, obj := range req.Objects {
		delete(m.objects, obj.Key)
		m.accessLog = append(m.accessLog, s3AccessEvent{
			Method: http.MethodDelete,
			Key:    obj.Key,
			Query:  "batch-delete",
		})
		resp.Deleted = append(resp.Deleted, deletedEntry{Key: obj.Key})
	}
	m.mu.Unlock()

	writeXML(w, http.StatusOK, resp)
}

func (m *mockS3Server) handleList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prefix := q.Get("prefix")
	delimiter := q.Get("delimiter")
	token := q.Get("continuation-token")
	if token == "" {
		token = q.Get("marker")
	}
	maxKeys := 1000
	if rawMax := q.Get("max-keys"); rawMax != "" {
		if parsed, err := strconv.Atoi(rawMax); err == nil && parsed > 0 {
			maxKeys = parsed
		}
	}

	m.listCalls.Add(1)
	m.recordAccess("LIST", prefix, r.URL.RawQuery, "", 0)

	m.mu.Lock()
	allKeys := make([]string, 0, len(m.objects))
	for k := range m.objects {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			allKeys = append(allKeys, k)
		}
	}
	slices.Sort(allKeys)

	type xmlContents struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
		ETag         string `xml:"ETag"`
		Size         int    `xml:"Size"`
		StorageClass string `xml:"StorageClass"`
	}
	type xmlCommonPrefix struct {
		Prefix string `xml:"Prefix"`
	}
	type listResult struct {
		XMLName               xml.Name          `xml:"ListBucketResult"`
		Xmlns                 string            `xml:"xmlns,attr"`
		Name                  string            `xml:"Name"`
		Prefix                string            `xml:"Prefix"`
		Delimiter             string            `xml:"Delimiter,omitempty"`
		KeyCount              int               `xml:"KeyCount"`
		MaxKeys               int               `xml:"MaxKeys"`
		IsTruncated           bool              `xml:"IsTruncated"`
		NextContinuationToken string            `xml:"NextContinuationToken,omitempty"`
		Contents              []xmlContents     `xml:"Contents"`
		CommonPrefixes        []xmlCommonPrefix `xml:"CommonPrefixes,omitempty"`
	}

	offset := 0
	if token != "" {
		if parsed, err := strconv.Atoi(token); err == nil && parsed >= 0 {
			offset = parsed
		}
	}

	var matched []xmlContents
	var commonPrefixes []xmlCommonPrefix
	seenPrefixes := make(map[string]struct{})
	for _, k := range allKeys {
		if delimiter != "" {
			rest := strings.TrimPrefix(k, prefix)
			if idx := strings.Index(rest, delimiter); idx >= 0 {
				cp := prefix + rest[:idx+len(delimiter)]
				if _, exists := seenPrefixes[cp]; !exists {
					seenPrefixes[cp] = struct{}{}
					commonPrefixes = append(commonPrefixes, xmlCommonPrefix{Prefix: cp})
				}
				continue
			}
		}
		obj := m.objects[k]
		matched = append(matched, xmlContents{
			Key:          k,
			LastModified: obj.lastModified.UTC().Format(time.RFC3339),
			ETag:         obj.etag,
			Size:         len(obj.data),
			StorageClass: "STANDARD",
		})
	}
	m.mu.Unlock()

	if offset > len(matched) {
		offset = len(matched)
	}
	end := offset + maxKeys
	isTruncated := false
	nextToken := ""
	if end < len(matched) {
		isTruncated = true
		nextToken = strconv.Itoa(end)
	} else {
		end = len(matched)
	}
	page := matched[offset:end]

	res := listResult{
		Xmlns:                 "http://s3.amazonaws.com/doc/2006-03-01/",
		Name:                  m.bucket,
		Prefix:                prefix,
		Delimiter:             delimiter,
		KeyCount:              len(page) + len(commonPrefixes),
		MaxKeys:               maxKeys,
		IsTruncated:           isTruncated,
		NextContinuationToken: nextToken,
		Contents:              page,
		CommonPrefixes:        commonPrefixes,
	}
	writeXML(w, http.StatusOK, res)
}

func (m *mockS3Server) handleInitiateMultipart(w http.ResponseWriter, key string) {
	m.multipartInitiates.Add(1)
	m.recordAccess("MULTIPART_INITIATE", key, "uploads", "", 0)
	m.mu.Lock()
	m.uploadSeq++
	uploadID := fmt.Sprintf("upload-%d", m.uploadSeq)
	m.uploads[uploadID] = &mockS3MultipartUpload{
		key:   key,
		parts: make(map[int][]byte),
	}
	m.mu.Unlock()

	var resp struct {
		XMLName  xml.Name `xml:"InitiateMultipartUploadResult"`
		Xmlns    string   `xml:"xmlns,attr"`
		Bucket   string   `xml:"Bucket"`
		Key      string   `xml:"Key"`
		UploadID string   `xml:"UploadId"`
	}
	resp.Xmlns = "http://s3.amazonaws.com/doc/2006-03-01/"
	resp.Bucket = m.bucket
	resp.Key = key
	resp.UploadID = uploadID
	writeXML(w, http.StatusOK, resp)
}

func (m *mockS3Server) handleUploadPart(w http.ResponseWriter, r *http.Request, key, uploadID, rawPartNum string) {
	partNum, err := strconv.Atoi(rawPartNum)
	if err != nil || partNum < 1 {
		writeS3Error(w, http.StatusBadRequest, "InvalidArgument", "invalid partNumber", key)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeS3Error(w, http.StatusBadRequest, "IncompleteBody", err.Error(), key)
		return
	}
	m.multipartParts.Add(1)
	m.multipartPartBytes.Add(int64(len(body)))
	m.recordAccess("MULTIPART_PART", key, r.URL.RawQuery, "", len(body))

	m.mu.Lock()
	up, ok := m.uploads[uploadID]
	if ok {
		up.parts[partNum] = body
	}
	m.mu.Unlock()
	if !ok {
		writeS3Error(w, http.StatusNotFound, "NoSuchUpload", "upload not found", key)
		return
	}

	w.Header().Set("ETag", storeETag(body))
	w.WriteHeader(http.StatusOK)
}

func (m *mockS3Server) handleCompleteMultipart(w http.ResponseWriter, _ *http.Request, key, uploadID string) {
	m.multipartCompletes.Add(1)
	m.recordAccess("MULTIPART_COMPLETE", key, "uploadId="+uploadID, "", 0)
	m.mu.Lock()
	up, ok := m.uploads[uploadID]
	if ok {
		delete(m.uploads, uploadID)
	}
	m.mu.Unlock()
	if !ok {
		writeS3Error(w, http.StatusNotFound, "NoSuchUpload", "upload not found", key)
		return
	}

	partNums := make([]int, 0, len(up.parts))
	for pn := range up.parts {
		partNums = append(partNums, pn)
	}
	slices.Sort(partNums)

	var combined bytes.Buffer
	for _, pn := range partNums {
		combined.Write(up.parts[pn])
	}
	data := combined.Bytes()
	etag := storeETag(data)

	m.mu.Lock()
	m.objects[key] = s3StoredObject{
		data:         data,
		etag:         etag,
		lastModified: time.Now().UTC(),
		contentType:  inferS3ContentType(key),
	}
	m.mu.Unlock()

	var resp struct {
		XMLName  xml.Name `xml:"CompleteMultipartUploadResult"`
		Xmlns    string   `xml:"xmlns,attr"`
		Location string   `xml:"Location"`
		Bucket   string   `xml:"Bucket"`
		Key      string   `xml:"Key"`
		ETag     string   `xml:"ETag"`
	}
	resp.Xmlns = "http://s3.amazonaws.com/doc/2006-03-01/"
	resp.Location = fmt.Sprintf("%s/%s/%s", m.srv.URL, m.bucket, key)
	resp.Bucket = m.bucket
	resp.Key = key
	resp.ETag = etag
	writeXML(w, http.StatusOK, resp)
}

func parseByteRange(hdr string, total int) (int, int, bool) {
	if total <= 0 || !strings.HasPrefix(hdr, "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimPrefix(hdr, "bytes=")
	if idx := strings.Index(spec, ","); idx >= 0 {
		spec = spec[:idx]
	}
	spec = strings.TrimSpace(spec)
	dash := strings.Index(spec, "-")
	if dash < 0 {
		return 0, 0, false
	}
	left := strings.TrimSpace(spec[:dash])
	right := strings.TrimSpace(spec[dash+1:])

	if left == "" {
		suffixLen, err := strconv.Atoi(right)
		if err != nil || suffixLen <= 0 {
			return 0, 0, false
		}
		start := total - suffixLen
		if start < 0 {
			start = 0
		}
		return start, total - 1, true
	}

	start, err := strconv.Atoi(left)
	if err != nil || start < 0 || start >= total {
		return 0, 0, false
	}
	if right == "" {
		return start, total - 1, true
	}
	end, err := strconv.Atoi(right)
	if err != nil || end < start {
		return 0, 0, false
	}
	if end >= total {
		end = total - 1
	}
	return start, end, true
}

func storeETag(data []byte) string {
	sum := md5.Sum(data)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

func inferS3ContentType(key string) string {
	if strings.HasSuffix(key, ".parquet") {
		return "application/vnd.apache.parquet"
	}
	return "application/octet-stream"
}

func writeXML(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(payload)
}

func writeS3Error(w http.ResponseWriter, status int, code, message, key string) {
	var errResp struct {
		XMLName xml.Name `xml:"Error"`
		Code    string   `xml:"Code"`
		Message string   `xml:"Message"`
		Key     string   `xml:"Key,omitempty"`
	}
	errResp.Code = code
	errResp.Message = message
	errResp.Key = key
	writeXML(w, status, errResp)
}

func TestMockS3ServerProtocol(t *testing.T) {
	s3 := newMockS3Server(t, "ducklake-bucket")
	cfg := s3.s3Config("telemetry")

	store, err := NewS3ObjectStore(cfg)
	if err != nil {
		t.Fatalf("NewS3ObjectStore: %v", err)
	}

	payload := []byte("0123456789abcdef")
	if err := store.PutObject(t.Context(), "telemetry/test.parquet", bytes.NewReader(payload), int64(len(payload))); err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	if got := s3.putCalls.Load(); got != 1 {
		t.Fatalf("putCalls = %d, want 1", got)
	}

	// Range GET -> 206 Partial Content
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s3.srv.URL+"/ducklake-bucket/telemetry/test.parquet", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Range", "bytes=4-9")
	resp, err := s3.srv.Client().Do(req)
	if err != nil {
		t.Fatalf("Range GET: %v", err)
	}
	gotRange, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(gotRange) != "456789" {
		t.Fatalf("Range GET = (%d, %q), want (206, %q)", resp.StatusCode, string(gotRange), "456789")
	}

	// HEAD -> 200 OK with Content-Length
	headReq, _ := http.NewRequestWithContext(t.Context(), http.MethodHead, s3.srv.URL+"/ducklake-bucket/telemetry/test.parquet", nil)
	headResp, err := s3.srv.Client().Do(headReq)
	if err != nil {
		t.Fatalf("HEAD: %v", err)
	}
	_ = headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK || headResp.Header.Get("Content-Length") != "16" {
		t.Fatalf("HEAD = (%d, len=%q), want (200, 16)", headResp.StatusCode, headResp.Header.Get("Content-Length"))
	}

	// LIST -> 1 object
	objs, err := store.ListObjects(t.Context(), "telemetry/")
	if err != nil || len(objs) != 1 || objs[0].Key != "telemetry/test.parquet" {
		t.Fatalf("ListObjects = (%+v, %v)", objs, err)
	}
	if got := s3.listCalls.Load(); got != 1 {
		t.Fatalf("listCalls = %d, want 1", got)
	}

	// Batch POST ?delete
	delReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, s3.srv.URL+"/ducklake-bucket?delete", strings.NewReader(`<Delete><Object><Key>telemetry/test.parquet</Key></Object></Delete>`))
	delResp, err := s3.srv.Client().Do(delReq)
	if err != nil {
		t.Fatalf("batch delete: %v", err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK || len(s3.keys("")) != 0 {
		t.Fatalf("batch delete = (%d, keys=%v)", delResp.StatusCode, s3.keys(""))
	}
}

func TestMockS3CountersTrackPutAndMultipart(t *testing.T) {
	s3 := newMockS3Server(t, "counter-bucket")
	key := "telemetry/counter.parquet"
	request := func(method, target string, body io.Reader) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, target, body)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := s3.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := request(http.MethodPut, s3.srv.URL+"/counter-bucket/"+key, strings.NewReader("direct"))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT status = %d", resp.StatusCode)
	}

	resp = request(http.MethodPost, s3.srv.URL+"/counter-bucket/"+key+"?uploads", nil)
	var initiated struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.NewDecoder(resp.Body).Decode(&initiated); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if initiated.UploadID == "" {
		t.Fatal("multipart initiation returned no upload ID")
	}

	resp = request(
		http.MethodPut,
		fmt.Sprintf("%s/counter-bucket/%s?uploadId=%s&partNumber=1", s3.srv.URL, key, initiated.UploadID),
		strings.NewReader("part-data"),
	)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload part status = %d", resp.StatusCode)
	}

	resp = request(
		http.MethodPost,
		fmt.Sprintf("%s/counter-bucket/%s?uploadId=%s", s3.srv.URL, key, initiated.UploadID),
		strings.NewReader("<CompleteMultipartUpload/>"),
	)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("complete multipart status = %d", resp.StatusCode)
	}

	counters := s3.counters()
	if counters.PUT != 1 || counters.PUTBytes != 6 {
		t.Fatalf("PUT counters = %+v", counters)
	}
	if counters.Multipart != 3 ||
		counters.MultipartInitiates != 1 ||
		counters.MultipartParts != 1 ||
		counters.MultipartCompletes != 1 ||
		counters.MultipartAborts != 0 ||
		counters.MultipartBytes != 9 {
		t.Fatalf("multipart counters = %+v", counters)
	}
	s3.resetCounters()
	if reset := s3.counters(); reset.PUT != 0 || reset.PUTBytes != 0 ||
		reset.Multipart != 0 || reset.MultipartBytes != 0 {
		t.Fatalf("reset counters = %+v", reset)
	}
}

func TestDuckLakeS3SevenPlusDaysZeroListCallsAndPartitionPruning(t *testing.T) {
	ctx := t.Context()
	s3 := newMockS3Server(t, "ducklake-bucket")
	s3Cfg := s3.s3Config("telemetry")

	tmp := t.TempDir()
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: filepath.Join(tmp, "catalog.ducklake"),
		S3:          s3Cfg,
		Retention:   30 * 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}

	t.Cleanup(func() { _ = engine.Close() })
	if !engine.S3Ready() {
		t.Fatal("expected S3Ready() = true")
	}

	// Ingest 10 consecutive days (Day 1..Day 10) across spans, metrics, and logs.
	day1 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for d := 0; d < 10; d++ {
		ts := day1.AddDate(0, 0, d)
		svc := fmt.Sprintf("svc-day-%02d", d+1)
		if err := engine.FlushBatch(ctx, ingest.Batch{
			Spans: []ingest.Span{{
				TraceID:     fmt.Sprintf("trace-%02d", d+1),
				SpanID:      fmt.Sprintf("span-%02d", d+1),
				ServiceName: svc,
				Name:        "op",
				Kind:        "SERVER",
				StartTime:   ts,
				EndTime:     ts.Add(5 * time.Millisecond),
				DurationMs:  5,
				StatusCode:  "OK",
			}},
			Metrics: []ingest.MetricPoint{{
				Name:        "req.count",
				ServiceName: svc,
				Type:        "sum",
				Timestamp:   ts,
				Value:       float64(d + 1),
			}},
			Logs: []ingest.LogRecord{{
				Timestamp:   ts,
				ServiceName: svc,
				Severity:    "INFO",
				Body:        fmt.Sprintf("log-day-%02d", d+1),
				TraceID:     fmt.Sprintf("trace-%02d", d+1),
			}},
		}); err != nil {
			t.Fatalf("FlushBatch(day %d): %v", d+1, err)
		}
	}

	allParquetKeys := s3.keys("telemetry/main/")
	if len(allParquetKeys) != 30 {
		t.Fatalf("expected 30 Parquet objects (10 days x 3 signals), got %d: %v", len(allParquetKeys), allParquetKeys)
	}

	// Reset HTTP counters before querying.
	s3.resetCounters()

	// 1. 8-day window (Day 3..Day 10) -> 8 rows per signal, 8 services, ZERO S3 LIST calls.
	start8 := day1.AddDate(0, 0, 2).Add(-time.Hour)
	end8 := day1.AddDate(0, 0, 9).Add(time.Hour)
	p8 := QueryParams{Start: start8, End: end8, Limit: 100}

	spans8, err := engine.QuerySpans(ctx, p8)
	if err != nil {
		t.Fatalf("QuerySpans(8d): %v", err)
	}
	if len(spans8) != 8 {
		t.Fatalf("QuerySpans(8d) len = %d, want 8", len(spans8))
	}
	metrics8, err := engine.QueryMetrics(ctx, p8)
	if err != nil {
		t.Fatalf("QueryMetrics(8d): %v", err)
	}
	if len(metrics8) != 8 {
		t.Fatalf("QueryMetrics(8d) len = %d, want 8", len(metrics8))
	}
	logs8, err := engine.QueryLogs(ctx, p8)
	if err != nil {
		t.Fatalf("QueryLogs(8d): %v", err)
	}
	if len(logs8) != 8 {
		t.Fatalf("QueryLogs(8d) len = %d, want 8", len(logs8))
	}
	svcs8, err := engine.ServicesWithParams(ctx, p8)
	if err != nil {
		t.Fatalf("ServicesWithParams(8d): %v", err)
	}
	wantSvcs8 := []string{
		"svc-day-03", "svc-day-04", "svc-day-05", "svc-day-06",
		"svc-day-07", "svc-day-08", "svc-day-09", "svc-day-10",
	}
	if !reflect.DeepEqual(svcs8, wantSvcs8) {
		t.Fatalf("ServicesWithParams(8d) = %v, want %v", svcs8, wantSvcs8)
	}
	if got := s3.listCalls.Load(); got != 0 {
		t.Fatalf("8-day queries issued %d S3 LIST calls, want 0 (events=%+v)", got, s3.accessedKeys("LIST"))
	}

	// 2. Full 10-day window -> 10 rows per signal, 10 services, ZERO S3 LIST calls.
	p10 := QueryParams{Start: day1.Add(-time.Hour), End: day1.AddDate(0, 0, 9).Add(time.Hour), Limit: 100}
	spans10, err := engine.QuerySpans(ctx, p10)
	if err != nil {
		t.Fatalf("QuerySpans(10d): %v", err)
	}
	if len(spans10) != 10 {
		t.Fatalf("QuerySpans(10d) len = %d, want 10", len(spans10))
	}
	metrics10, err := engine.QueryMetrics(ctx, p10)
	if err != nil {
		t.Fatalf("QueryMetrics(10d): %v", err)
	}
	if len(metrics10) != 10 {
		t.Fatalf("QueryMetrics(10d) len = %d, want 10", len(metrics10))
	}
	logs10, err := engine.QueryLogs(ctx, p10)
	if err != nil {
		t.Fatalf("QueryLogs(10d): %v", err)
	}
	if len(logs10) != 10 {
		t.Fatalf("QueryLogs(10d) len = %d, want 10", len(logs10))
	}
	svcs10, err := engine.ServicesWithParams(ctx, p10)
	if err != nil {
		t.Fatalf("ServicesWithParams(10d): %v", err)
	}
	if len(svcs10) != 10 {
		t.Fatalf("ServicesWithParams(10d) len = %d, want 10 (%v)", len(svcs10), svcs10)
	}
	if got := s3.listCalls.Load(); got != 0 {
		t.Fatalf("10-day queries issued %d S3 LIST calls, want 0", got)
	}

	// 3. Narrow 1-day query (Day 5) on a fresh engine (cold file cache) -> ZERO S3 LIST calls AND partition pruning (only Day 5 files fetched).
	if err := engine.Close(); err != nil {
		t.Fatalf("close ingest engine: %v", err)
	}
	queryEngine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: filepath.Join(tmp, "catalog.ducklake"),
		S3:          s3Cfg,
		Retention:   30 * 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine(queryEngine): %v", err)
	}
	defer func() { _ = queryEngine.Close() }()

	s3.resetCounters()
	day5 := day1.AddDate(0, 0, 4)
	pDay5 := QueryParams{Start: day5.Add(-time.Hour), End: day5.Add(time.Hour), Limit: 100}

	spans5, err := queryEngine.QuerySpans(ctx, pDay5)
	if err != nil || len(spans5) != 1 || spans5[0].ServiceName != "svc-day-05" {
		t.Fatalf("QuerySpans(day5) = (%+v, %v), want 1 row for svc-day-05", spans5, err)
	}
	traces5, err := queryEngine.QueryTraces(ctx, pDay5)
	if err != nil || len(traces5.Traces) != 1 ||
		traces5.Traces[0].TraceID != "trace-05" ||
		traces5.Traces[0].SpanCount != 1 {
		t.Fatalf("QueryTraces(day5) = (%+v, %v), want grouped trace-05", traces5, err)
	}
	metrics5, err := queryEngine.QueryMetrics(ctx, pDay5)
	if err != nil || len(metrics5) != 1 || metrics5[0].ServiceName != "svc-day-05" {
		t.Fatalf("QueryMetrics(day5) = (%+v, %v), want 1 row for svc-day-05", metrics5, err)
	}
	logs5, err := queryEngine.QueryLogs(ctx, pDay5)
	if err != nil || len(logs5) != 1 || logs5[0].ServiceName != "svc-day-05" {
		t.Fatalf("QueryLogs(day5) = (%+v, %v), want 1 row for svc-day-05", logs5, err)
	}
	if got := s3.listCalls.Load(); got != 0 {
		t.Fatalf("1-day query issued %d S3 LIST calls, want 0", got)
	}

	fetchedSet := make(map[string]struct{})
	for _, k := range s3.accessedKeys(http.MethodGet) {
		fetchedSet[k] = struct{}{}
	}
	if len(fetchedSet) == 0 || len(fetchedSet) >= len(allParquetKeys) {
		t.Fatalf("expected partition pruning to fetch strictly fewer than %d files, fetched %d: %v", len(allParquetKeys), len(fetchedSet), fetchedSet)
	}
	for k := range fetchedSet {
		if !strings.Contains(k, "/year=2026/month=12/day=5/") {
			t.Fatalf("partition pruning violation: fetched non-Day-5 object %q (all fetched=%v)", k, fetchedSet)
		}
	}

	// Exact-ID reads intentionally have no list-time predicates: the catalog
	// still locates every retained object without S3 LIST calls.
	s3.resetCounters()
	detailStart := time.Now()
	detail, err := queryEngine.QueryTrace(ctx, TraceDetailParams{TraceID: "trace-05", Limit: 10})
	t.Logf("S3 exact trace lookup after reopen elapsed=%s", time.Since(detailStart))
	if err != nil || detail.Truncated || len(detail.Spans) != 1 || detail.Spans[0].TraceID != "trace-05" {
		t.Fatalf("QueryTrace(trace-05) = (%+v, %v)", detail, err)
	}
	if got := s3.listCalls.Load(); got != 0 {
		t.Fatalf("exact trace query issued %d S3 LIST calls, want 0", got)
	}
}

func TestDuckLakeS3SixHourCompactionReducesColdReads(t *testing.T) {
	ctx := t.Context()
	s3 := newMockS3Server(t, "compaction-bucket")
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:           filepath.Join(t.TempDir(), "catalog.ducklake"),
		S3:                    s3.s3Config("telemetry"),
		CompactionMinFiles:    8,
		CompactionMaxFileSize: 4096,
		CompactionMaxFiles:    128,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	dayStart := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for day := range 29 {
		metric := ingest.MetricPoint{
			Name: "requests", ServiceName: "api", Type: "gauge",
			Timestamp: dayStart.AddDate(0, 0, day).Add(12 * time.Hour),
			Value:     float64(day),
		}
		if err := engine.FlushBatch(ctx, ingest.Batch{Metrics: []ingest.MetricPoint{metric}}); err != nil {
			t.Fatalf("FlushBatch(day %d): %v", day, err)
		}
	}
	finalDay := dayStart.AddDate(0, 0, 29)
	for minute := range 100 {
		metric := ingest.MetricPoint{
			Name: "requests", ServiceName: "api", Type: "gauge",
			Timestamp: finalDay.Add(time.Duration(minute) * time.Minute),
			Value:     float64(minute),
		}
		if err := engine.FlushBatch(ctx, ingest.Batch{Metrics: []ingest.MetricPoint{metric}}); err != nil {
			t.Fatalf("FlushBatch(minute %d): %v", minute, err)
		}
	}

	ranges := []struct {
		name       string
		start, end time.Time
	}{
		{"1m", finalDay.Add(50 * time.Minute), finalDay.Add(51 * time.Minute)},
		{"1h", finalDay, finalDay.Add(time.Hour)},
		{"30d", dayStart, finalDay.Add(2 * time.Hour)},
	}
	queryCounts := func() (map[string]int, map[string]int) {
		t.Helper()
		rows := make(map[string]int, len(ranges))
		reads := make(map[string]int, len(ranges))
		for _, window := range ranges {
			s3.resetCounters()
			metrics, err := engine.QueryMetrics(ctx, QueryParams{
				MetricName: "requests", Start: window.start, End: window.end, Limit: 500,
			})
			if err != nil {
				t.Fatalf("QueryMetrics(%s): %v", window.name, err)
			}
			if s3.listCalls.Load() != 0 {
				t.Fatalf("QueryMetrics(%s) issued %d LIST calls", window.name, s3.listCalls.Load())
			}
			rows[window.name] = len(metrics)
			reads[window.name] = len(s3.uniqueAccessedKeys(http.MethodGet))
		}
		return rows, reads
	}

	beforeRows, beforeReads := queryCounts()
	report, err := engine.RunCompaction(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.FilesMerged == 0 || report.FilesCreated == 0 {
		t.Fatalf("compaction report = %+v", report)
	}
	afterRows, afterReads := queryCounts()
	if !reflect.DeepEqual(afterRows, beforeRows) {
		t.Fatalf("query rows changed: before=%v after=%v", beforeRows, afterRows)
	}
	if beforeReads["30d"] == 0 {
		t.Fatal("baseline 30d query unexpectedly read no objects")
	}
	reduction := 100 * (beforeReads["30d"] - afterReads["30d"]) / beforeReads["30d"]
	if reduction < 70 {
		t.Fatalf("30d object reads: before=%d after=%d reduction=%d%%, want >=70%% (report=%+v)",
			beforeReads["30d"], afterReads["30d"], reduction, report)
	}

	late := ingest.MetricPoint{
		Name: "requests", ServiceName: "api", Type: "gauge",
		Timestamp: finalDay.Add(119*time.Minute + 30*time.Second), Value: 1000,
	}
	if err := engine.FlushBatch(ctx, ingest.Batch{Metrics: []ingest.MetricPoint{late}}); err != nil {
		t.Fatal(err)
	}
	lateMetrics, err := engine.QueryMetrics(ctx, QueryParams{
		MetricName: "requests", Start: finalDay.Add(119 * time.Minute), End: finalDay.Add(121 * time.Minute), Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(lateMetrics) != 1 || lateMetrics[0].Value != 1000 {
		t.Fatalf("late metric query = %+v", lateMetrics)
	}
}

func TestDuckLakeS3MaintenanceAndCatalogBackupRestore(t *testing.T) {
	ctx := t.Context()
	s3 := newMockS3Server(t, "ducklake-bucket")
	s3Cfg := s3.s3Config("telemetry")

	backupStore, err := NewS3ObjectStore(s3Cfg)
	if err != nil {
		t.Fatalf("NewS3ObjectStore: %v", err)
	}

	tmp := t.TempDir()
	catPath := filepath.Join(tmp, "catalog.ducklake")
	now := time.Now().UTC().Truncate(time.Second)

	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        catPath,
		S3:                 s3Cfg,
		Retention:          30 * 24 * time.Hour,
		SnapshotExpireAge:  time.Second,
		CatalogBackupStore: backupStore,
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}

	oldTS := now.Add(-40 * 24 * time.Hour)
	recentTS := now.Add(-2 * time.Hour)

	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "tr-old", SpanID: "sp-old", ServiceName: "expired-svc", Name: "old-op", Kind: "SERVER", StartTime: oldTS, EndTime: oldTS.Add(time.Millisecond), DurationMs: 1, StatusCode: "OK"},
			{TraceID: "tr-new", SpanID: "sp-new", ServiceName: "active-svc", Name: "new-op", Kind: "SERVER", StartTime: recentTS, EndTime: recentTS.Add(time.Millisecond), DurationMs: 2, StatusCode: "OK"},
		},
		Metrics: []ingest.MetricPoint{
			{Name: "cpu", ServiceName: "expired-svc", Type: "gauge", Timestamp: oldTS, Value: 10},
			{Name: "cpu", ServiceName: "active-svc", Type: "gauge", Timestamp: recentTS, Value: 42},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: oldTS, ServiceName: "expired-svc", Severity: "INFO", Body: "old log", TraceID: "tr-old"},
			{Timestamp: recentTS, ServiceName: "active-svc", Severity: "WARN", Body: "new log", TraceID: "tr-new"},
		},
	}); err != nil {
		t.Fatalf("FlushBatch: %v", err)
	}

	oldDayPrefix := fmt.Sprintf("year=%d/month=%d/day=%d/", oldTS.Year(), int(oldTS.Month()), oldTS.Day())
	var oldKeysBefore []string
	for _, k := range s3.keys("telemetry/main/") {
		if strings.Contains(k, oldDayPrefix) {
			oldKeysBefore = append(oldKeysBefore, k)
		}
	}
	if len(oldKeysBefore) != 3 {
		t.Fatalf("expected 3 old-day S3 objects before maintenance, got %v", oldKeysBefore)
	}

	// Advance maintNow past SnapshotExpireAge (1s) so snapshots expire and old objects get physically deleted.
	maintNow := now.Add(30 * time.Second)
	report, err := engine.RunMaintenance(ctx, maintNow)
	if err != nil {
		t.Fatalf("RunMaintenance: %v", err)
	}
	if report.SpansDeleted != 1 || report.MetricsDeleted != 1 || report.LogsDeleted != 1 {
		t.Fatalf("unexpected deletion counts: %+v", report)
	}
	if report.SnapshotsExpired == 0 {
		t.Fatalf("expected SnapshotsExpired > 0, got %+v", report)
	}
	if !report.CatalogBackedUp || report.CatalogBackupKey != "telemetry/_catalog/catalog.ducklake" {
		t.Fatalf("expected catalog backup uploaded to telemetry/_catalog/catalog.ducklake, got %+v", report)
	}

	// Verify expired S3 objects were physically deleted and catalog backup exists in mock S3.
	for _, oldKey := range oldKeysBefore {
		if _, exists := s3.getObjectBytes(oldKey); exists {
			t.Fatalf("expected expired S3 object %q to be deleted after maintenance", oldKey)
		}
	}
	backupBytes, ok := s3.getObjectBytes("telemetry/_catalog/catalog.ducklake")
	if !ok || len(backupBytes) == 0 {
		t.Fatalf("expected non-empty catalog backup in mock S3 at telemetry/_catalog/catalog.ducklake")
	}

	if err := engine.Close(); err != nil {
		t.Fatalf("close original engine: %v", err)
	}

	// Download backed-up catalog to a brand-new path, open fresh DuckLakeEngine against mock S3, and read with 0 LIST calls.
	restoredPath := filepath.Join(t.TempDir(), "restored.ducklake")
	if err := os.WriteFile(restoredPath, backupBytes, 0o600); err != nil {
		t.Fatalf("write restored catalog: %v", err)
	}

	s3.resetCounters()
	restoredEngine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: restoredPath,
		S3:          s3Cfg,
		Retention:   30 * 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine(restored): %v", err)
	}
	defer func() { _ = restoredEngine.Close() }()

	spans, err := restoredEngine.QuerySpans(ctx, QueryParams{Limit: 100})
	if err != nil || len(spans) != 1 || spans[0].SpanID != "sp-new" {
		t.Fatalf("restored QuerySpans = (%+v, %v), want 1 span sp-new", spans, err)
	}
	metrics, err := restoredEngine.QueryMetrics(ctx, QueryParams{Limit: 100})
	if err != nil || len(metrics) != 1 || metrics[0].Value != 42 {
		t.Fatalf("restored QueryMetrics = (%+v, %v), want 1 metric value=42", metrics, err)
	}
	logs, err := restoredEngine.QueryLogs(ctx, QueryParams{Limit: 100})
	if err != nil || len(logs) != 1 || logs[0].Body != "new log" {
		t.Fatalf("restored QueryLogs = (%+v, %v), want 1 log 'new log'", logs, err)
	}
	svcs, err := restoredEngine.Services(ctx)
	if err != nil || !reflect.DeepEqual(svcs, []string{"active-svc"}) {
		t.Fatalf("restored Services = (%v, %v), want [active-svc]", svcs, err)
	}
	if got := s3.listCalls.Load(); got != 0 {
		t.Fatalf("restored queries issued %d S3 LIST calls, want 0", got)
	}
	waitForServiceIndex(t, restoredEngine)
	t.Logf("restored catalog service index diagnostics: %+v", restoredEngine.Diagnostics().ServiceIndex)
	s3.resetCounters()
	afterRebuild, err := restoredEngine.Services(ctx)
	if err != nil || !reflect.DeepEqual(afterRebuild, []string{"active-svc"}) {
		t.Fatalf("rebuilt restored Services = (%v, %v), want [active-svc]", afterRebuild, err)
	}
	if got := s3.counters(); got.GET != 0 || got.LIST != 0 {
		t.Fatalf("rebuilt restored service index touched S3: %+v", got)
	}
}

func TestDuckLakeS3RetentionDisabledMaintenanceIndexReopensWithoutTelemetryGET(t *testing.T) {
	ctx := t.Context()
	s3 := newMockS3Server(t, "ducklake-bucket")
	s3Cfg := s3.s3Config("telemetry")
	dir := t.TempDir()
	catalog := filepath.Join(dir, "catalog.ducklake")
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:       catalog,
		S3:                s3Cfg,
		Retention:         0,
		SnapshotExpireAge: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{{
			TraceID: "keep", SpanID: "keep", ServiceName: "s3-retained", Name: "op",
			StartTime: now, EndTime: now.Add(time.Millisecond), DurationMs: 1,
		}},
		Metrics: []ingest.MetricPoint{{
			Name: "requests", ServiceName: "s3-retained", Type: "sum", Timestamp: now, Value: 1,
		}},
		Logs: []ingest.LogRecord{{
			Timestamp: now, ServiceName: "s3-retained", Body: "keep",
		}},
	}); err != nil {
		_ = engine.Close()
		t.Fatal(err)
	}
	if report, err := engine.RunMaintenance(ctx, now.Add(time.Hour)); err != nil {
		_ = engine.Close()
		t.Fatalf("RunMaintenance: %v (%+v)", err, report)
	}
	maintained := engine.Diagnostics().ServiceIndex
	if !maintained.Valid || maintained.Services != 1 || maintained.Rebuilds != 0 {
		_ = engine.Close()
		t.Fatalf("post-maintenance index = %+v", maintained)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: catalog,
		S3:          s3Cfg,
		Retention:   0,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	after := reopened.Diagnostics().ServiceIndex
	if !after.Valid || after.Rebuilds != 0 || after.Generation != maintained.Generation {
		t.Fatalf("reopened index: maintained=%+v reopened=%+v", maintained, after)
	}
	s3.resetCounters()
	seen, err := reopened.ServiceLastSeen(ctx, QueryParams{})
	if err != nil || len(seen) != 1 || !seen["s3-retained"].Equal(now) {
		t.Fatalf("retained service = %v, %v", seen, err)
	}
	if counters := s3.counters(); counters.GET != 0 || counters.LIST != 0 {
		t.Fatalf("reopened valid index touched S3 telemetry: %+v", counters)
	}
}

// TestDuckLakeS3TraceReadsStayInsideTimeWindow guards the trace read paths
// against scanning every retained span file. Trace IDs are random, so file
// trace_id statistics cannot prune; only the time bounds can.
func TestDuckLakeS3TraceReadsStayInsideTimeWindow(t *testing.T) {
	ctx := t.Context()
	s3 := newMockS3Server(t, "trace-window")
	catalog := filepath.Join(t.TempDir(), "catalog.ducklake")
	opts := DuckLakeOptions{CatalogPath: catalog, S3: s3.s3Config("telemetry"), Retention: 30 * 24 * time.Hour}
	engine, err := NewDuckLakeEngine(opts)
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	const tracesPerFlush = 10
	day1 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	traceIDs := make(map[int]string)
	for day := range 5 {
		for flush := range 4 {
			ts := day1.AddDate(0, 0, day).Add(time.Duration(flush) * time.Minute)
			// Like production, each flush file holds several traces, so its
			// trace_id min/max statistics span most of the ID space.
			var spans []ingest.Span
			for range tracesPerFlush {
				traceID := fmt.Sprintf("%016x%016x", rng.Uint64(), rng.Uint64())
				traceIDs[day] = traceID
				spans = append(spans,
					ingest.Span{TraceID: traceID, SpanID: fmt.Sprintf("%016x", rng.Uint64()), ServiceName: "api", Name: "GET /", StartTime: ts, EndTime: ts.Add(5 * time.Millisecond), DurationMs: 5, StatusCode: "OK"},
					ingest.Span{TraceID: traceID, SpanID: fmt.Sprintf("%016x", rng.Uint64()), ServiceName: "db", Name: "query", StartTime: ts.Add(time.Millisecond), EndTime: ts.Add(3 * time.Millisecond), DurationMs: 2, StatusCode: "OK"},
				)
			}
			if err := engine.FlushBatch(ctx, ingest.Batch{Spans: spans}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	lastDay := day1.AddDate(0, 0, 4)
	wantDay := fmt.Sprintf("/day=%d/", lastDay.Day())
	assertOnlyDay := func(t *testing.T, what string) {
		t.Helper()
		fetched := s3.uniqueAccessedKeys(http.MethodGet)
		if len(fetched) == 0 {
			t.Fatalf("%s fetched no span files", what)
		}
		for _, key := range fetched {
			if !strings.Contains(key, wantDay) {
				t.Fatalf("%s fetched %q outside the queried day (fetched=%v)", what, key, fetched)
			}
		}
	}
	// A fresh engine per read keeps DuckDB's external file cache cold.
	open := func(t *testing.T) *DuckLakeEngine {
		t.Helper()
		e, err := NewDuckLakeEngine(opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		s3.resetCounters()
		return e
	}

	t.Run("search", func(t *testing.T) {
		e := open(t)
		page, err := e.QueryTraces(ctx, QueryParams{Start: lastDay.Add(-time.Hour), End: lastDay.Add(time.Hour), Limit: 100})
		if err != nil || len(page.Traces) != 4*tracesPerFlush || page.Traces[0].SpanCount != 2 {
			t.Fatalf("QueryTraces = (%+v, %v), want %d two-span traces", page, err, 4*tracesPerFlush)
		}
		assertOnlyDay(t, "trace search")
	})
	t.Run("detail", func(t *testing.T) {
		e := open(t)
		detail, err := e.QueryTrace(ctx, TraceDetailParams{
			TraceID: traceIDs[4], Limit: 10,
			Start: lastDay.Add(-time.Hour), End: lastDay.Add(time.Hour),
		})
		if err != nil || len(detail.Spans) != 2 {
			t.Fatalf("QueryTrace = (%+v, %v), want 2 spans", detail, err)
		}
		assertOnlyDay(t, "trace detail")
	})
	t.Run("detail summary", func(t *testing.T) {
		e := open(t)
		page, err := e.QueryTraces(ctx, QueryParams{TraceID: traceIDs[4], Start: lastDay.Add(3 * time.Minute), End: lastDay.Add(3 * time.Minute), Limit: 1})
		if err != nil || len(page.Traces) != 1 || page.Traces[0].SpanCount != 2 {
			t.Fatalf("summary = (%+v, %v)", page, err)
		}
		assertOnlyDay(t, "trace summary")
	})
}
