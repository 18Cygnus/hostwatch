package check

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

var trusted authority

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "check")
	if err != nil {
		log.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Unix(0, 0), NotAfter: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)}
	trusted.key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &trusted.key.PublicKey, trusted.key)
	if err != nil {
		log.Fatal(err)
	}
	if trusted.cert, err = x509.ParseCertificate(der); err != nil {
		log.Fatal(err)
	}
	roots := filepath.Join(dir, "roots.pem")
	if err := os.WriteFile(roots, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		log.Fatal(err)
	}
	os.Setenv("SSL_CERT_FILE", roots)
	os.Setenv("SSL_CERT_DIR", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func (a authority) issue(t *testing.T, notAfter time.Time, hosts ...string) tls.Certificate {
	t.Helper()
	return a.issueBetween(t, time.Unix(0, 0), notAfter, hosts...)
}

func (a authority) issueBetween(t *testing.T, notBefore, notAfter time.Time, hosts ...string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: notBefore, NotAfter: notAfter, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			leaf.IPAddresses = append(leaf.IPAddresses, ip)
		} else {
			leaf.DNSNames = append(leaf.DNSNames, h)
		}
	}
	parent, signer := a.cert, a.key
	if parent == nil {
		parent, signer = leaf, key
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, parent, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func web(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func secureWeb(t *testing.T, cert tls.Certificate, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewUnstartedServer(h)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	return s.URL
}

func listen(t *testing.T, address string) *net.TCPListener {
	t.Helper()
	l, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l.(*net.TCPListener)
}

func heldPort(t *testing.T, ip string, port int) (int, string) {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: netip.MustParseAddr(ip).As4(), Port: port}); err != nil {
		t.Fatal(err)
	}
	bound, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	return fd, netip.AddrPortFrom(netip.MustParseAddr(ip), uint16(bound.(*syscall.SockaddrInet4).Port)).String()
}

func silentPort(t *testing.T, ip string, port int) string {
	t.Helper()
	fd, address := heldPort(t, ip, port)
	if err := syscall.Listen(fd, 0); err != nil {
		t.Fatal(err)
	}
	for range 8 {
		c, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err != nil {
			return address
		}
		t.Cleanup(func() { c.Close() })
	}
	t.Fatal("the queue of", address, "never filled")
	return ""
}

func resolving(t *testing.T, table map[string][]string, delay time.Duration) {
	t.Helper()
	real := net.DefaultResolver
	t.Cleanup(func() { net.DefaultResolver = real })
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go answerDNS(server, table, delay)
		return client, nil
	}}
}

func answerDNS(c net.Conn, table map[string][]string, delay time.Duration) {
	defer c.Close()
	var size [2]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return
	}
	q := make([]byte, binary.BigEndian.Uint16(size[:]))
	if _, err := io.ReadFull(c, q); err != nil {
		return
	}
	var labels []string
	i := 12
	for q[i] != 0 {
		labels = append(labels, string(q[i+1:i+1+int(q[i])]))
		i += 1 + int(q[i])
	}
	qtype := binary.BigEndian.Uint16(q[i+1:])
	addrs := table[strings.Join(labels, ".")]
	var records []byte
	count := 0
	for _, s := range addrs {
		a := netip.MustParseAddr(s)
		if (a.Is4() && qtype == 1) || (a.Is6() && qtype == 28) {
			count++
			records = append(records, 0xc0, 0x0c)
			records = binary.BigEndian.AppendUint16(records, qtype)
			records = append(records, 0, 1, 0, 0, 0, 0)
			records = binary.BigEndian.AppendUint16(records, uint16(len(a.AsSlice())))
			records = append(records, a.AsSlice()...)
		}
	}
	flags := byte(0x80)
	if len(addrs) == 0 {
		flags = 0x83
	}
	out := append([]byte{0, 0}, q[0], q[1], 0x81, flags, 0, 1, 0, byte(count), 0, 0, 0, 0)
	out = append(out, q[12:i+5]...)
	out = append(out, records...)
	binary.BigEndian.PutUint16(out, uint16(len(out)-2))
	time.Sleep(delay)
	c.Write(out)
}

func prober() *Prober {
	p := New(testkit.Guard(), clock.Real{})
	p.routed = func() bool { return true }
	return p
}

func httpSpec(url string) Spec {
	return Spec{Type: HTTP, Target: url, Timeout: 5 * time.Second, Method: "GET", ExpectedStatus: "200-399", MaxRedirects: 5}
}

func probe(t *testing.T, s Spec) Result {
	t.Helper()
	return prober().Probe(t.Context(), s)
}

func expect(t *testing.T, got Result, reason Code, status int) {
	t.Helper()
	if got.Error != reason || got.StatusCode != status || got.OK != (reason == "") {
		t.Errorf("got ok=%v error=%q status=%d, want error=%q status=%d", got.OK, got.Error, got.StatusCode, reason, status)
	}
	answered := reason == "" || reason == Status || reason == Keyword
	if (got.LatencyMS != nil) != answered {
		t.Errorf("latency recorded = %v for error %q", got.LatencyMS != nil, got.Error)
	}
}

func inNewNamespace(t *testing.T, asRoot bool) bool {
	t.Helper()
	const marker = "HW_CHECK_CHILD"
	if os.Getenv(marker) == t.Name() {
		return true
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), marker+"="+t.Name())
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET, Pdeathsig: syscall.SIGKILL}
	if asRoot {
		cmd.SysProcAttr.UidMappings = []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}}
		cmd.SysProcAttr.GidMappings = []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}
	}
	out, err := cmd.CombinedOutput()
	switch {
	case cmd.ProcessState == nil:
		t.Skipf("no user namespace here: %v", err)
	case err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()):
		t.Fatalf("%v\n%s", err, out)
	}
	return false
}
