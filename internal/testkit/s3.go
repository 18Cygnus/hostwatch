package testkit

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	S3AccessKey = "TESTKEYIDTEST"
	S3SecretKey = "TESTSECRETKEY+TEST/TEST"
	S3Region    = "test-region"
)

type S3 struct {
	URL    string
	Bucket string
	Now    func() time.Time
	Fault  func(w http.ResponseWriter, r *http.Request, body []byte) bool

	mu       sync.Mutex
	objects  map[string][]byte
	requests []string
}

func NewS3(t testing.TB, now func() time.Time) *S3 {
	s := &S3{Bucket: "hw-backups", Now: now, objects: map[string][]byte{}}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	s.URL = server.URL
	return s
}

func (s *S3) Put(key string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = data
}

func (s *S3) Object(key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.objects[key]
	return data, ok
}

func (s *S3) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.objects))
}

func (s *S3) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func (s *S3) SetFault(fault func(http.ResponseWriter, *http.Request, []byte) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Fault = fault
}

func S3Error(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	io.WriteString(w, "<?xml version=\"1.0\"?><Error><Code>"+code+"</Code><Message>no</Message></Error>")
}

func (s *S3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	fault := s.Fault
	s.mu.Unlock()
	if fault != nil && fault(w, r, body) {
		return
	}
	if code, status := s.refuses(r, body); code != "" {
		S3Error(w, status, code)
		return
	}
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if host, _, ok := strings.Cut(r.Host, "."+strings.TrimPrefix(s.URL, "http://")); ok && host != "" {
		bucket, key = host, strings.TrimPrefix(r.URL.Path, "/")
	}
	if bucket != s.Bucket {
		S3Error(w, http.StatusNotFound, "NoSuchBucket")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case r.Method == http.MethodPut:
		s.objects[key] = body
	case r.Method == http.MethodDelete:
		delete(s.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case key != "":
		data, ok := s.objects[key]
		if !ok {
			S3Error(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Write(data)
	default:
		s.list(w, r.URL.Query())
	}
}

func (s *S3) list(w http.ResponseWriter, query url.Values) {
	type object struct {
		Key  string
		Size int
	}
	var page struct {
		XMLName               xml.Name `xml:"ListBucketResult"`
		Contents              []object
		IsTruncated           bool
		NextContinuationToken string `xml:",omitempty"`
	}
	most, _ := strconv.Atoi(query.Get("max-keys"))
	prefix, after := query.Get("prefix"), query.Get("continuation-token")
	for _, key := range slices.Sorted(maps.Keys(s.objects)) {
		rest, ok := strings.CutPrefix(key, prefix)
		if !ok || key <= after || query.Get("delimiter") == "/" && strings.Contains(rest, "/") {
			continue
		}
		if len(page.Contents) == most {
			page.IsTruncated, page.NextContinuationToken = true, page.Contents[most-1].Key
			break
		}
		page.Contents = append(page.Contents, object{key, len(s.objects[key])})
	}
	xml.NewEncoder(w).Encode(page)
}

func (s *S3) refuses(r *http.Request, body []byte) (code string, status int) {
	fields := map[string]string{}
	given, ok := strings.CutPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ")
	for _, part := range strings.Split(given, ", ") {
		name, value, _ := strings.Cut(part, "=")
		fields[name] = value
	}
	access, scope, _ := strings.Cut(fields["Credential"], "/")
	if !ok || access != S3AccessKey {
		return "InvalidAccessKeyId", http.StatusForbidden
	}
	stamp := r.Header.Get("X-Amz-Date")
	at, err := time.Parse("20060102T150405Z", stamp)
	if err != nil || at.Sub(s.Now()).Abs() > 15*time.Minute {
		return "RequestTimeTooSkewed", http.StatusForbidden
	}
	if scope != stamp[:8]+"/"+S3Region+"/s3/aws4_request" {
		return "AuthorizationHeaderMalformed", http.StatusBadRequest
	}
	sum := sha256.Sum256(body)
	if r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(sum[:]) {
		return "XAmzContentSHA256Mismatch", http.StatusBadRequest
	}
	var canonical strings.Builder
	path, _, _ := strings.Cut(r.RequestURI, "?")
	canonical.WriteString(r.Method + "\n" + path + "\n" + strings.ReplaceAll(r.URL.Query().Encode(), "+", "%20") + "\n")
	for _, name := range strings.Split(fields["SignedHeaders"], ";") {
		value := r.Header.Get(name)
		if name == "host" {
			value = r.Host
		}
		canonical.WriteString(name + ":" + value + "\n")
	}
	canonical.WriteString("\n" + fields["SignedHeaders"] + "\n" + r.Header.Get("X-Amz-Content-Sha256"))
	digest := sha256.Sum256([]byte(canonical.String()))
	key := []byte("AWS4" + S3SecretKey)
	for _, part := range append(strings.Split(scope, "/"), "AWS4-HMAC-SHA256\n"+stamp+"\n"+scope+"\n"+hex.EncodeToString(digest[:])) {
		h := hmac.New(sha256.New, key)
		io.WriteString(h, part)
		key = h.Sum(nil)
	}
	if hex.EncodeToString(key) != fields["Signature"] {
		return "SignatureDoesNotMatch", http.StatusForbidden
	}
	return "", 0
}
