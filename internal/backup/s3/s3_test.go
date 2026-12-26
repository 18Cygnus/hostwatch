package s3

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func bucket(fake *testkit.S3) Bucket {
	return Bucket{Endpoint: fake.URL, Name: fake.Bucket, Region: testkit.S3Region, AccessKey: testkit.S3AccessKey,
		SecretKey: testkit.S3SecretKey, PathStyle: true, Client: testkit.Guard(), Clock: clock.Real{}}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return c
}

type direct struct{ handler http.Handler }

func (d direct) Do(req *http.Request, _ netguard.Options) (*http.Response, error) {
	received := req.Clone(req.Context())
	received.Host, received.RequestURI = req.URL.Host, req.URL.RequestURI()
	if received.Body == nil {
		received.Body = http.NoBody
	}
	rec := httptest.NewRecorder()
	d.handler.ServeHTTP(rec, received)
	return rec.Result(), nil
}

func TestFR_BACKUP_05_PutListGetDeleteInBothAddressStyles(t *testing.T) {
	for _, style := range []string{"path", "virtual-host"} {
		t.Run(style, func(t *testing.T) {
			fake := testkit.NewS3(t, time.Now)
			b := bucket(fake)
			if style == "virtual-host" {
				b.PathStyle, b.Client = false, direct{fake}
			}
			const key = "a folder/b+c$d=ä.tar.gz"
			data := bytes.Repeat([]byte("x"), 100<<10)
			if err := b.Put(ctx(t), key, bytes.NewReader(data)); err != nil {
				t.Fatal(err)
			}
			if got, ok := fake.Object(key); !ok || !bytes.Equal(got, data) {
				t.Fatal("stored", len(got), fake.Keys())
			}
			listed, err := b.List(ctx(t), "a folder/")
			if err != nil || len(listed) != 1 || listed[key] != int64(len(data)) {
				t.Fatal(listed, err)
			}
			var got bytes.Buffer
			if err := b.Get(ctx(t), key, &got, int64(len(data))); err != nil || !bytes.Equal(got.Bytes(), data) {
				t.Fatal(got.Len(), err)
			}
			if err := b.Delete(ctx(t), key); err != nil || len(fake.Keys()) != 0 {
				t.Fatal(err, fake.Keys())
			}
			if err := b.Put(ctx(t), "empty", bytes.NewReader(nil)); err != nil {
				t.Fatal("an empty object:", err)
			}
			want := "PUT /hw-backups/" + key
			if style == "virtual-host" {
				want = "PUT /" + key
			}
			if seen := fake.Requests(); seen[0] != want {
				t.Fatal(seen[0])
			}
		})
	}
}

func TestFR_BACKUP_05_WithoutARegionTheRequestIsSignedForUsEast1(t *testing.T) {
	var signed string
	b := bucket(testkit.NewS3(t, time.Now))
	b.Region, b.Client = "", direct{http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { signed = r.Header.Get("Authorization") })}
	if err := b.Delete(ctx(t), "k"); err != nil || !strings.Contains(signed, "/us-east-1/s3/aws4_request") {
		t.Fatal(err, signed)
	}
}

func TestFR_BACKUP_05_AListOfMoreThanOnePageIsReadToTheEnd(t *testing.T) {
	fake := testkit.NewS3(t, time.Now)
	for i := range 3*pageSize + 1 {
		fake.Put(fmt.Sprintf("p/backup-%05d", i), []byte("x"))
	}
	fake.Put("p/sub/backup-1", nil)
	fake.Put("other", nil)
	listed, err := bucket(fake).List(ctx(t), "p/")
	if err != nil || len(listed) != 3*pageSize+1 {
		t.Fatal(len(listed), err)
	}
	if n := len(fake.Requests()); n != 4 {
		t.Fatal("requests:", n)
	}
}

func TestFR_BACKUP_05_AFullPageOfTheLongestNamesIsRead(t *testing.T) {
	fake := testkit.NewS3(t, time.Now)
	for i := range pageSize {
		fake.Put(fmt.Sprintf("%s-%03d", strings.Repeat("&", 1000), i), nil)
	}
	if listed, err := bucket(fake).List(ctx(t), ""); err != nil || len(listed) != pageSize {
		t.Fatal(len(listed), err)
	}
}

func TestFR_BACKUP_05_AListThatNeverEndsIsGivenUp(t *testing.T) {
	fake := testkit.NewS3(t, time.Now)
	fake.SetFault(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		io.WriteString(w, "<ListBucketResult><IsTruncated>true</IsTruncated><NextContinuationToken>again</NextContinuationToken></ListBucketResult>")
		return true
	})
	if _, err := bucket(fake).List(ctx(t), ""); Code(err) != "bad_response" || len(fake.Requests()) != 2 {
		t.Fatal(err, len(fake.Requests()))
	}
}

func TestAC_SEC_22_EveryRefusalBecomesAFixedCode(t *testing.T) {
	for want, answer := range map[string]func(http.ResponseWriter){
		"access_denied":    func(w http.ResponseWriter) { testkit.S3Error(w, 403, "AccessDenied") },
		"bucket_not_found": func(w http.ResponseWriter) { testkit.S3Error(w, 404, "NoSuchBucket") },
		"clock_skew":       func(w http.ResponseWriter) { testkit.S3Error(w, 403, "RequestTimeTooSkewed") },
		"wrong_region":     func(w http.ResponseWriter) { testkit.S3Error(w, 400, "AuthorizationHeaderMalformed") },
		"http_5xx":         func(w http.ResponseWriter) { testkit.S3Error(w, 500, "SECRET internal detail") },
		"http_4xx":         func(w http.ResponseWriter) { w.WriteHeader(400) },
		"http_3xx": func(w http.ResponseWriter) {
			w.Header().Set("Location", "http://169.254.169.254/")
			testkit.S3Error(w, 301, "PermanentRedirect")
		},
		"bad_response": func(w http.ResponseWriter) { w.WriteHeader(201) },
	} {
		fake := testkit.NewS3(t, time.Now)
		fake.SetFault(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool { answer(w); return true })
		err := bucket(fake).Put(ctx(t), "k", strings.NewReader("x"))
		if Code(err) != want || err.Error() != "s3: "+want {
			t.Errorf("%s: %v (%s)", want, err, Code(err))
		}
		if len(fake.Requests()) != 1 {
			t.Errorf("%s: %v", want, fake.Requests())
		}
	}
}

func TestAC_SEC_22_ARefusedDownloadSaysWhyHoweverSmallItWasToBe(t *testing.T) {
	fake := testkit.NewS3(t, time.Now)
	if err := bucket(fake).Get(ctx(t), "missing", io.Discard, 1); Code(err) != "object_not_found" {
		t.Fatal(err)
	}
}

func TestAC_SEC_22_AForbiddenAnswerWithoutAReasonIsStillAccessDenied(t *testing.T) {
	fake := testkit.NewS3(t, time.Now)
	fake.SetFault(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool { w.WriteHeader(403); return true })
	if err := bucket(fake).Delete(ctx(t), "k"); Code(err) != "access_denied" {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_05_RetryAfterIsReadAndKeptWithinAnHour(t *testing.T) {
	now := testkit.Epoch
	for header, want := range map[string]time.Duration{"120": 2 * time.Minute, "999999": time.Hour, "-5": 0, "soon": 0,
		now.Add(5 * time.Minute).Format(http.TimeFormat): 5 * time.Minute, now.Add(-time.Hour).Format(http.TimeFormat): 0} {
		fake := testkit.NewS3(t, time.Now)
		fake.SetFault(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
			w.Header().Set("Retry-After", header)
			testkit.S3Error(w, 503, "SlowDown")
			return true
		})
		b := bucket(fake)
		b.Clock = clock.NewFake(now)
		var refused *Error
		if err := b.Delete(ctx(t), "k"); !errors.As(err, &refused) || refused.RetryAfter != want || refused.Code != "http_5xx" {
			t.Errorf("%q: %v %+v", header, err, refused)
		}
	}
}

func TestFR_BACKUP_05_ADownloadThatIsShortOrTooLongIsRefused(t *testing.T) {
	for name, tt := range map[string]struct {
		code  string
		fault func(http.ResponseWriter)
	}{
		"cut short": {"connect_failed", func(w http.ResponseWriter) {
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "only this")
		}},
		"no length":     {"incomplete", func(w http.ResponseWriter) { io.WriteString(w, "x"); w.(http.Flusher).Flush() }},
		"over the most": {"too_large", func(w http.ResponseWriter) { io.WriteString(w, strings.Repeat("x", 101)) }},
	} {
		fake := testkit.NewS3(t, time.Now)
		fake.SetFault(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool { tt.fault(w); return true })
		if err := bucket(fake).Get(ctx(t), "k", io.Discard, 100); Code(err) != tt.code {
			t.Errorf("%s: %v (%s), want %s", name, err, Code(err), tt.code)
		}
	}
}

func TestFR_BACKUP_05_ADownloadOverOneMiBArrivesWhole(t *testing.T) {
	fake := testkit.NewS3(t, time.Now)
	data := bytes.Repeat([]byte("y"), 3<<20)
	fake.Put("k", data)
	var got bytes.Buffer
	if err := bucket(fake).Get(ctx(t), "k", &got, 4<<20); err != nil || !bytes.Equal(got.Bytes(), data) {
		t.Fatal(got.Len(), err)
	}
}

func TestFR_BACKUP_05_ATransferThatStopsMovingIsGivenUp(t *testing.T) {
	stall = 200 * time.Millisecond
	t.Cleanup(func() { stall = 2 * time.Minute })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	held := []net.Conn{}
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			held = append(held, conn)
		}
	}()
	b := bucket(testkit.NewS3(t, time.Now))
	b.Endpoint = "http://" + listener.Addr().String()
	for name, transfer := range map[string]func() error{
		"upload":   func() error { return b.Put(ctx(t), "k", bytes.NewReader(make([]byte, 64<<20))) },
		"download": func() error { return b.Get(ctx(t), "k", io.Discard, 10) },
	} {
		started := time.Now()
		if err := transfer(); Code(err) != "timeout" || time.Since(started) > 10*time.Second {
			t.Errorf("%s: %v after %v", name, err, time.Since(started))
		}
	}
	listener.Close()
	<-accepted
	for _, conn := range held {
		conn.Close()
	}
}

func TestFR_BACKUP_05_ASlowTransferThatKeepsMovingIsNotGivenUp(t *testing.T) {
	stall = 300 * time.Millisecond
	t.Cleanup(func() { stall = 2 * time.Minute })
	fake := testkit.NewS3(t, time.Now)
	fake.SetFault(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		w.Header().Set("Content-Length", "10")
		for range 10 {
			io.WriteString(w, "x")
			w.(http.Flusher).Flush()
			time.Sleep(150 * time.Millisecond)
		}
		return true
	})
	if err := bucket(fake).Get(ctx(t), "k", io.Discard, 10); err != nil {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_05_ASlowUploadThatKeepsMovingIsNotGivenUp(t *testing.T) {
	stall = 300 * time.Millisecond
	t.Cleanup(func() { stall = 2 * time.Minute })
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		for {
			if _, err := io.CopyN(io.Discard, r.Body, 1<<20); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}))
	t.Cleanup(server.Close)
	b := bucket(testkit.NewS3(t, time.Now))
	b.Endpoint = server.URL
	if err := b.Put(ctx(t), "k", bytes.NewReader(make([]byte, 32<<20))); err != nil {
		t.Fatal(err)
	}
}

func TestAC_SEC_09_FR_BACKUP_05_PrivateAndMetadataEndpointsAreRefusedWhenConnecting(t *testing.T) {
	for endpoint, allow := range map[string]bool{"http://169.254.169.254": true, "http://10.0.0.5:9000": false,
		"http://[fd00:ec2::254]": true, "http://127.0.0.1:9000": true} {
		b := bucket(testkit.NewS3(t, time.Now))
		b.Endpoint, b.Client = endpoint, netguard.New(func() bool { return allow })
		if err := b.Put(ctx(t), "k", strings.NewReader("x")); Code(err) != "blocked_target" {
			t.Errorf("%s: %v", endpoint, err)
		}
	}
}

func TestFR_BACKUP_05_AnEndpointIsAHostAndNothingElse(t *testing.T) {
	for endpoint, want := range map[string]error{
		"http://nas.lan:9000": nil, "https://s3.example.test/": nil, "http://[::1]:3900": nil,
		"nas.lan:9000": netguard.ErrInvalidTarget, "ftp://x": netguard.ErrInvalidTarget, "http://": netguard.ErrInvalidTarget,
		"http://x/bucket": netguard.ErrInvalidTarget, "http://x?a=1": netguard.ErrInvalidTarget, "http://x?": netguard.ErrInvalidTarget,
		"http://x#f": netguard.ErrInvalidTarget, "": netguard.ErrInvalidTarget, "http://x y": netguard.ErrInvalidTarget,
		"http://user:pass@x": netguard.ErrCredentials,
	} {
		if _, err := ParseEndpoint(endpoint); !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", endpoint, err, want)
		}
	}
	b := Bucket{Endpoint: "http://x/path"}
	if err := b.Delete(ctx(t), "k"); Code(err) != "bad_endpoint" {
		t.Error(err)
	}
}

func TestFR_BACKUP_05_CodesOfOtherErrors(t *testing.T) {
	for want, err := range map[string]error{"interrupted": context.Canceled, "timeout": context.DeadlineExceeded, "failed": io.ErrClosedPipe,
		"dns_failed": &netguard.Error{Code: netguard.DNSFailed}} {
		if got := Code(err); got != want {
			t.Errorf("%v: %s, want %s", err, got, want)
		}
	}
	if !slices.Contains([]string{"s3: x"}, (&Error{Code: "x"}).Error()) {
		t.Error("message")
	}
}
