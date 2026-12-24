package collect

import (
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
)

func TestFR_AGENT_02_HostFactsAreValidForTheHub(t *testing.T) {
	root := t.TempDir()
	r := newRig(t, Options{RootFS: root}, map[string]string{
		"stat":                "cpu 1 2 3 4\ncpu0 1 2 3 4\ncpu1 1 2 3 4\nintr 5\nbtime 1798600000\n",
		"sys/kernel/hostname": "app-jkt-03\n",
	})
	r.addrs = func() []netip.Addr {
		var all []netip.Addr
		for _, a := range []string{"127.0.0.1", "fe80::1", "10.0.0.2", "2001:db8::1", "203.0.113.17", "10.0.0.2"} {
			all = append(all, netip.MustParseAddr(a))
		}
		return all
	}
	if err := os.MkdirAll(filepath.Join(root, "usr/lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "usr/lib/os-release"), []byte("NAME=x\nPRETTY_NAME=\"Ubuntu 24.04.1 LTS"+strings.Repeat("é", 100)+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ram, used := int64(8<<30), int64(1)
	got := r.Host(proto.Sample{MemTotalBytes: &ram, Disks: []proto.Disk{{Mount: "/", TotalBytes: 100, UsedBytes: &used}, {Mount: "/d", TotalBytes: 20, UsedBytes: &used}}})
	if got.Hostname != "app-jkt-03" || got.Cores != 2 || *got.RAMTotalBytes != ram || *got.DiskTotalBytes != 120 ||
		!got.BootTime.Equal(time.Unix(1798600000, 0)) || got.BootTime.Location() != time.UTC ||
		!strings.HasPrefix(*got.OSName, "Ubuntu 24.04.1 LTS") || len([]rune(*got.OSName)) != 100 ||
		!slices.Equal(got.Addresses, []string{"203.0.113.17", "2001:db8::1", "10.0.0.2"}) ||
		got.Arch != runtime.GOARCH {
		t.Fatalf("%+v", got)
	}
	req := proto.EnrollRequest{ProtocolVersion: 1, AgentVersion: "0.1.0", Host: got}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestFR_AGENT_02_HostFactsSurviveAnUnreadableHost(t *testing.T) {
	r := newRig(t, Options{RootFS: t.TempDir()}, nil)
	r.addrs = func() []netip.Addr { return nil }
	req := proto.EnrollRequest{ProtocolVersion: 1, AgentVersion: "0.1.0", Host: r.Host(proto.Sample{})}
	if err := req.Validate(); err != nil {
		t.Fatalf("%v: %+v", err, req.Host)
	}
}

func TestFR_AGENT_02_E1_02_TheMachineIDIsReadUnderTheRootOfTheHost(t *testing.T) {
	root := t.TempDir()
	c := New(Options{RootFS: root})
	if got := c.MachineID(); got != "" {
		t.Fatal("a root without a machine id: ", got)
	}
	path := filepath.Join(root, "etc", "machine-id")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := c.MachineID(); got != "" {
		t.Fatal("a machine id that cannot be read: ", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("c0ffee00c0ffee00c0ffee00c0ffee00\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	if got := c.MachineID(); got != "c0ffee00c0ffee00c0ffee00c0ffee00" {
		t.Fatalf("%q", got)
	}
}
