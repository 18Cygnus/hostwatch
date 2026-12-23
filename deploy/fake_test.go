package deploy

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json/v2"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
)

type fakeHub struct {
	*httptest.Server
	mu      sync.Mutex
	files   map[string]http.HandlerFunc
	enrolls []proto.EnrollRequest
	tokens  []string
	pushes  []proto.PushRequest
	down    bool
	revoked bool
}

func newHub(t *testing.T) *fakeHub {
	t.Helper()
	h := &fakeHub{files: map[string]http.HandlerFunc{}}
	h.Server = httptest.NewUnstartedServer(h)
	h.Config.ErrorLog = log.New(io.Discard, "", 0)
	h.StartTLS()
	t.Cleanup(h.Close)
	return h
}

func (h *fakeHub) ca() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: h.Certificate().Raw})
}

func (h *fakeHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	reply := func(status int, v any) {
		w.WriteHeader(status)
		_ = json.MarshalWrite(w, v)
	}
	switch r.URL.Path {
	case "/agent/v1/enroll":
		var req proto.EnrollRequest
		if err := proto.Decode(r.Body, r.Header.Get("Content-Encoding"), &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Header.Get("Authorization") == "Bearer hwe_TESTREFUSED" {
			reply(http.StatusUnauthorized, map[string]string{"code": "invalid_credentials"})
			return
		}
		h.enrolls, h.tokens = append(h.enrolls, req), append(h.tokens, r.Header.Get("Authorization"))
		reply(http.StatusCreated, proto.EnrollResponse{
			HostID: fmt.Sprintf("hst_TEST%d", len(h.enrolls)), Name: "app-jkt-03", AgentSecret: "hwa_TESTTESTTEST",
			Group: proto.GroupRef{ID: "grp_TEST", Name: "Ungrouped"}, ServerTime: time.Now().UTC(),
			Hints: proto.Hints{IntervalSeconds: 10, MinAgentVersion: "0.0.0", LatestAgentVersion: "0.0.0"},
		})
	case "/agent/v1/push":
		if h.revoked {
			reply(http.StatusUnauthorized, map[string]string{"code": "invalid_credentials"})
			return
		}
		if h.down {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var req proto.PushRequest
		if err := proto.Decode(r.Body, r.Header.Get("Content-Encoding"), &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		h.pushes = append(h.pushes, req)
		reply(http.StatusOK, proto.PushResponse{
			ServerTime: time.Now().UTC(), HostID: fmt.Sprintf("hst_TEST%d", len(h.enrolls)), Accepted: len(req.Samples),
			Hints: proto.Hints{IntervalSeconds: 10, MinAgentVersion: "0.0.0", LatestAgentVersion: "0.0.0"},
		})
	default:
		if serve, ok := h.files[r.URL.Path]; ok {
			serve(w, r)
			return
		}
		http.NotFound(w, r)
	}
}

func (h *fakeHub) seen() ([]proto.EnrollRequest, []proto.PushRequest) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.enrolls), slices.Clone(h.pushes)
}

func content(data []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }
}

func archiveName(version string) string {
	return "hostwatch_" + version + "_linux_" + runtime.GOARCH + ".tar.gz"
}

func (h *fakeHub) release(t *testing.T, version string, binary []byte) (base string) {
	t.Helper()
	return h.archive(t, version, tar.Header{Name: "hw", Mode: 0o755, Size: int64(len(binary))}, binary)
}

func (h *fakeHub) archive(t *testing.T, version string, member tar.Header, data []byte) (base string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	err := tw.WriteHeader(&member)
	if err == nil {
		_, err = tw.Write(data)
	}
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = gz.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	dir := "/dl/" + version + "/"
	h.mu.Lock()
	defer h.mu.Unlock()
	h.files[dir+archiveName(version)] = content(buf.Bytes())
	h.files[dir+"checksums.txt"] = content(fmt.Appendf(nil, "%064d  hostwatch_%s_linux_riscv64.tar.gz\n%x  %s\n",
		0, version, sha256.Sum256(buf.Bytes()), archiveName(version)))
	return h.URL + "/dl/" + version
}

func write(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}
