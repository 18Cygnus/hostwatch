package collect

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/version"
)

var update = flag.Bool("update", false, "rewrite golden files")

var epoch = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

type vfs struct{ bsize, frsize, blocks, bfree, bavail int64 }

type rig struct {
	*Collector
	clock *clock.Fake
	proc  string
	sys   string
	log   *bytes.Buffer
	disks map[string]vfs
}

func newRig(t testing.TB, o Options, files map[string]string) *rig {
	t.Helper()
	dir := t.TempDir()
	r := &rig{clock: clock.NewFake(epoch), proc: filepath.Join(dir, "proc"), sys: filepath.Join(dir, "sys"), log: &bytes.Buffer{}, disks: map[string]vfs{}}
	o.ProcRoot, o.SysRoot, o.Clock = r.proc, r.sys, r.clock
	o.RootFS = cmp.Or(o.RootFS, "/")
	o.Log = slog.New(slog.NewTextHandler(r.log, nil))
	r.Collector = New(o)
	r.statfs = func(path string, st *syscall.Statfs_t) error {
		d, ok := r.disks[path]
		if !ok {
			return fs.ErrNotExist
		}
		st.Bsize, st.Frsize = d.bsize, d.frsize
		st.Blocks, st.Bfree, st.Bavail = uint64(d.blocks), uint64(d.bfree), uint64(d.bavail)
		return nil
	}
	for name, body := range files {
		r.write(t, name, body)
	}
	return r
}

func (r *rig) write(t testing.TB, name, body string) {
	t.Helper()
	path := filepath.Join(r.proc, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) physical(t testing.TB, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := os.MkdirAll(filepath.Join(r.sys, "class/net", n, "device"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func (r *rig) sample(t testing.TB) proto.Sample {
	t.Helper()
	s := r.Collect(context.Background())
	mustValidate(t, s)
	return s
}

func (r *rig) after(t testing.TB, d time.Duration) proto.Sample {
	t.Helper()
	r.clock.Advance(d)
	return r.sample(t)
}

func mustValidate(t testing.TB, s proto.Sample) {
	t.Helper()
	ram := int64(1)
	req := proto.PushRequest{
		ProtocolVersion: version.ProtocolVersion, AgentVersion: "test", SentAt: epoch, IntervalSeconds: 15,
		Host:    proto.HostInfo{Hostname: "h", Cores: 1, RAMTotalBytes: &ram},
		Samples: []proto.Sample{s},
	}
	if err := req.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	var b bytes.Buffer
	if err := json.MarshalWrite(&b, req); err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back proto.PushRequest
	if err := proto.Decode(&b, "", &back); err != nil {
		t.Fatalf("decode: %v", err)
	}
}

func netdev(ifaces ...any) string {
	s := "Inter-|   Receive |  Transmit\n face |bytes packets|bytes packets\n"
	for i := 0; i < len(ifaces); i += 3 {
		s += fmt.Sprintf("%6s: %d 1 0 0 0 0 0 0 %d 1 0 0 0 0 0 0\n", ifaces[i], ifaces[i+1], ifaces[i+2])
	}
	return s
}

func cpuline(user, system, idle, iowait int) string {
	return fmt.Sprintf("cpu  %d 0 %d %d %d 0 0 0 0 0\n", user, system, idle, iowait)
}

func show(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func wantFloat(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 1e-9 {
		t.Errorf("%s = %s, want %v", name, show(got), want)
	}
}

func TestFR_AGENT_04_GoldenThreeMachines(t *testing.T) {
	for name, rootFS := range map[string]string{"debian-amd64": "/", "oracle-a1-arm64": "/", "container": "/host/root"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join("testdata", name)
			r := newRig(t, Options{RootFS: rootFS}, nil)
			r.ProcRoot, r.SysRoot = filepath.Join(dir, "proc"), filepath.Join(dir, "sys")
			var table map[string][5]int64
			data, err := os.ReadFile(filepath.Join(dir, "statfs.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &table); err != nil {
				t.Fatal(err)
			}
			for path, v := range table {
				r.disks[path] = vfs{v[0], v[1], v[2], v[3], v[4]}
			}
			first := r.sample(t)
			r.ProcRoot = overlay(t, filepath.Join(dir, "proc"), filepath.Join(dir, "next"))
			got := []proto.Sample{first, r.after(t, 15*time.Second)}
			pretty, err := json.Marshal(got, jsontext.WithIndent("  "))
			if err != nil {
				t.Fatal(err)
			}
			golden := filepath.Join(dir, "golden.json")
			if *update {
				if err := os.WriteFile(golden, append(pretty, '\n'), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if string(pretty)+"\n" != string(want) {
				t.Fatalf("got:\n%s\nwant:\n%s", pretty, want)
			}
			if r.log.Len() != 0 {
				t.Fatalf("unexpected log: %s", r.log)
			}
		})
	}
}

func overlay(t *testing.T, base, over string) string {
	t.Helper()
	dir := t.TempDir()
	for _, src := range []string{base, over} {
		err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(src, path)
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			dst := filepath.Join(dir, rel)
			return errors.Join(os.MkdirAll(filepath.Dir(dst), 0o755), os.WriteFile(dst, data, 0o644))
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestFR_AGENT_04_CPUFromTwoReadings(t *testing.T) {
	for name, tc := range map[string]struct {
		before, after string
		want          *float64
	}{
		"idle and iowait are idle":                  {cpuline(100, 100, 800, 100), cpuline(130, 110, 850, 110), ptr(40.0)},
		"fully idle":                                {cpuline(100, 100, 800, 0), cpuline(100, 100, 900, 0), ptr(0.0)},
		"fully busy":                                {cpuline(100, 100, 800, 0), cpuline(200, 100, 800, 0), ptr(100.0)},
		"iowait goes backwards":                     {cpuline(100, 100, 800, 500), cpuline(130, 110, 860, 400), ptr(40.0)},
		"only iowait goes backwards":                {cpuline(100, 100, 800, 500), cpuline(100, 100, 800, 400), nil},
		"nothing elapsed":                           {cpuline(1, 1, 1, 1), cpuline(1, 1, 1, 1), nil},
		"all counters reset":                        {cpuline(100, 100, 800, 100), cpuline(1, 1, 8, 1), nil},
		"steal is busy, guest is not counted twice": {"cpu  100 0 0 100 0 0 0 0 0 0\n", "cpu  150 0 0 150 0 0 0 100 50 0\n", ptr(75.0)},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, Options{}, map[string]string{"stat": tc.before})
			r.sample(t)
			r.write(t, "stat", tc.after)
			got := r.after(t, 15*time.Second).CPUPct
			if tc.want == nil {
				if got != nil {
					t.Fatalf("cpu_pct = %v, want null", *got)
				}
				return
			}
			wantFloat(t, "cpu_pct", got, *tc.want)
		})
	}
}

func ptr[T any](v T) *T { return &v }

func TestFR_AGENT_04_FirstSampleHasNoRates(t *testing.T) {
	r := newRig(t, Options{}, map[string]string{"stat": cpuline(1, 1, 1, 1), "net/dev": netdev("eth0", 10, 10)})
	s := r.sample(t)
	if s.IntervalSeconds != nil || s.CPUPct != nil || s.NetRxBps != nil || s.NetTxBps != nil {
		t.Fatalf("first sample = %s", show(s))
	}
	s = r.after(t, 15*time.Second)
	if s.IntervalSeconds == nil || *s.IntervalSeconds != 15 {
		t.Fatalf("interval = %s", show(s.IntervalSeconds))
	}
	wantFloat(t, "net_rx_bps", s.NetRxBps, 0)
}

func TestFR_AGENT_04_NetworkCounterAnomalies(t *testing.T) {
	r := newRig(t, Options{}, nil)
	step := func(label string, rx, tx *float64, ifaces ...any) {
		t.Helper()
		r.write(t, "net/dev", netdev(ifaces...))
		s := r.after(t, 10*time.Second)
		if show(s.NetRxBps) != show(rx) || show(s.NetTxBps) != show(tx) {
			t.Errorf("%s: rx %s tx %s, want %s %s", label, show(s.NetRxBps), show(s.NetTxBps), show(rx), show(tx))
		}
	}
	step("first", nil, nil, "eth0", 1000, 1000, "eth1", 500, 500)
	step("normal", ptr(100.0), ptr(200.0), "eth0", 2000, 3000, "eth1", 500, 500)
	step("rx goes backwards", nil, ptr(10.0), "eth0", 100, 3100, "eth1", 500, 500)
	step("normal again", ptr(10.0), ptr(10.0), "eth0", 200, 3200, "eth1", 500, 500)
	step("counter wraps", nil, nil, "eth0", 1, 1, "eth1", 500, 500)
	step("interface gone", nil, nil, "eth0", 101, 101)
	step("normal without it", ptr(10.0), ptr(10.0), "eth0", 201, 201)
	step("interface back with a high counter", nil, nil, "eth0", 301, 301, "eth1", 900000000, 900000000)
	step("normal with it", ptr(20.0), ptr(20.0), "eth0", 401, 401, "eth1", 900000100, 900000100)
	step("interface replaced", nil, nil, "eth0", 501, 501, "eth2", 900000200, 900000200)
	step("normal after replacement", ptr(10.0), ptr(10.0), "eth0", 601, 601, "eth2", 900000200, 900000200)
	step("original back", nil, nil, "eth0", 601, 601, "eth1", 900000100, 900000100)
	step("impossible jump", nil, nil, "eth0", 20_000_000_000_000, 20_000_000_000_000, "eth1", 900000100, 900000100)
}

func TestFR_AGENT_04_InterfaceSelection(t *testing.T) {
	excluded := []any{"lo", "docker0", "br-1a2b", "veth12", "cni0", "flannel.1", "virbr0", "tun0", "tap0", "wg0", "tailscale0", "ztabcdef12"}
	for name, tc := range map[string]struct {
		ifaces   string
		physical []string
		present  []string
		want     []string
	}{
		"excluded names are dropped even when physical": {"", []string{"eth0", "lo", "docker0"}, []string{"eth0"}, []string{"eth0"}},
		"bond counts its slaves only":                   {"", []string{"eth0", "eth1"}, []string{"eth0", "eth1", "bond0"}, []string{"eth0", "eth1"}},
		"bridge and vlan are not counted again":         {"", []string{"eno1"}, []string{"eno1", "br0", "eno1.100", "vlan7", "macvlan0"}, []string{"eno1"}},
		"guest with only virtual interfaces":            {"", nil, []string{"venet0"}, []string{"venet0"}},
		"HW_NET_IFACES wins over both rules":            {"wg0, bond0", []string{"eth0"}, []string{"eth0", "bond0"}, []string{"wg0", "bond0"}},
		"HW_NET_IFACES names nothing present":           {"eth9", []string{"eth0"}, []string{"eth0"}, nil},
		"LXC guest does not add its VPNs to eth0":       {"", nil, []string{"eth0", "tailscale0", "ztabcdef12"}, []string{"eth0"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, Options{NetIfaces: tc.ifaces}, nil)
			r.physical(t, tc.physical...)
			var all []any
			for _, n := range excluded {
				all = append(all, n, 5, 5)
			}
			for _, n := range tc.present {
				if !slices.Contains(excluded, any(n)) {
					all = append(all, n, 5, 5)
				}
			}
			r.write(t, "net/dev", netdev(all...))
			got := r.readNet()
			var names []string
			for n := range got {
				names = append(names, n)
			}
			slices.Sort(names)
			slices.Sort(tc.want)
			if !slices.Equal(names, tc.want) {
				t.Fatalf("counted %q, want %q", names, tc.want)
			}
		})
	}
}

func (r *rig) master(t testing.TB, lower, upper string) {
	t.Helper()
	dir := filepath.Join(r.sys, "class/net", lower)
	if err := errors.Join(os.MkdirAll(dir, 0o755), os.MkdirAll(filepath.Join(r.sys, "class/net", upper), 0o755), os.Symlink(filepath.Join("..", upper), filepath.Join(dir, "master"))); err != nil {
		t.Fatal(err)
	}
}

func TestFR_AGENT_04_SlaveOfAPhysicalInterfaceIsNotCountedTwice(t *testing.T) {
	r := newRig(t, Options{}, map[string]string{"net/dev": netdev("eth0", 0, 0, "enP2s1", 0, 0, "eth1", 0, 0, "eth2", 0, 0, "bond0", 0, 0)})
	r.physical(t, "eth0", "enP2s1", "eth1", "eth2")
	r.master(t, "enP2s1", "eth0")
	r.master(t, "eth1", "bond0")
	r.master(t, "eth2", "bond0")
	r.sample(t)
	r.write(t, "net/dev", netdev("eth0", 1500000, 1500000, "enP2s1", 1500000, 1500000, "eth1", 150, 150, "eth2", 150, 150, "bond0", 300, 300))
	s := r.after(t, 15*time.Second)
	wantFloat(t, "net_rx_bps", s.NetRxBps, 100020)
	wantFloat(t, "net_tx_bps", s.NetTxBps, 100020)
}

func mountLine(dev, root, point, fstype string) string {
	return fmt.Sprintf("1 1 %s %s %s rw shared:1 - %s src rw\n", dev, root, point, fstype)
}

func mounts(d []proto.Disk) []string {
	out := []string{}
	for _, x := range d {
		out = append(out, x.Mount)
	}
	return out
}

func half() vfs { return vfs{4096, 4096, 1000, 500, 400} }

func TestFR_AGENT_04_MountSelection(t *testing.T) {
	long := "/" + strings.Repeat("é", 300)
	info := mountLine("8:1", "/", "/", "ext4") +
		mountLine("8:1", "/var/www", "/a", "ext4") +
		mountLine("8:1", "/", "/mnt/same-device-again", "ext4") +
		mountLine("0:40", "/@", "/pool", "btrfs") +
		mountLine("0:40", "/@home", "/pool/home", "btrfs") +
		mountLine("0:41", "/", "/merged", "overlay") +
		mountLine("0:42", "/", "/run", "tmpfs") +
		mountLine("0:43", "/", "/proc", "proc") +
		mountLine("0:44", "/", "/sys/firmware/efi/efivars", "efivarfs") +
		mountLine("0:45", "/", "/remote", "fuse.sshfs") +
		mountLine("8:2", "/", `/with\040space\011tab\134slash`, "xfs") +
		mountLine("8:3", "/", "/bad\xff\xfename", "ext4") +
		mountLine("8:4", "/", long, "ext4") +
		mountLine("8:5", "/", "/nbsp\u00a0here", "ext4") +
		mountLine("8:6", "/", "/hidden", "ext4") +
		mountLine("0:46", "/", "/hidden", "tmpfs") +
		mountLine("8:7", "/", "/empty", "ext4") +
		mountLine("8:8", "/", "/gone", "ext4")
	r := newRig(t, Options{}, map[string]string{"self/mountinfo": info})
	for _, p := range []string{"/", "/a", "/mnt/same-device-again", "/pool", "/pool/home", "/merged", "/run", "/proc", "/sys/firmware/efi/efivars", "/remote", "/with space\ttab\\slash", "/bad\xff\xfename", long, "/nbsp\u00a0here", "/hidden"} {
		r.disks[p] = half()
	}
	r.disks["/empty"] = vfs{bsize: 4096}
	got := mounts(r.sample(t).Disks)
	want := []string{"/", "/bad\uFFFDname", "/nbsp\u00a0here", "/pool", "/with space\ttab\\slash", "/" + strings.Repeat("é", 254)}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("mounts = %q, want %q", got, want)
	}
}

func TestFR_AGENT_04_RootStaysWhenItsFilesystemIsMountedElsewhere(t *testing.T) {
	for name, info := range map[string]string{
		"btrfs with the top level mounted": mountLine("0:40", "/@", "/", "btrfs") +
			mountLine("0:40", "/@home", "/home", "btrfs") +
			mountLine("0:40", "/", "/mnt/btr_pool", "btrfs"),
		"ostree": mountLine("8:1", "/ostree/deploy/os/deploy/abc.0", "/", "ext4") +
			mountLine("8:1", "/", "/sysroot", "ext4"),
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, Options{}, map[string]string{"self/mountinfo": info})
			for _, p := range []string{"/", "/home", "/mnt/btr_pool", "/sysroot"} {
				r.disks[p] = half()
			}
			if got := mounts(r.sample(t).Disks); !slices.Equal(got, []string{"/"}) {
				t.Fatalf("mounts = %q", got)
			}
		})
	}
}

func TestFR_AGENT_04_SameDeviceKeepsOneStableName(t *testing.T) {
	r := newRig(t, Options{}, map[string]string{"self/mountinfo": mountLine("8:1", "/", "/mnt/b", "ext4") + mountLine("8:1", "/", "/mnt/a", "ext4")})
	r.disks["/mnt/a"], r.disks["/mnt/b"] = half(), half()
	for range 50 {
		if got := mounts(r.after(t, 15*time.Second).Disks); !slices.Equal(got, []string{"/mnt/a"}) {
			t.Fatalf("mounts = %q", got)
		}
	}
}

func TestFR_ALERT_05_ARY118_ADiskMountedElsewhereTooIsNotNamedAfterTheFileManager(t *testing.T) {
	for _, own := range []string{mountLine("8:1", "/", "/mnt/family-backups", "ext4"), mountLine("8:1", "/photos", "/srv/photos-of-the-family", "ext4")} {
		r := newRig(t, Options{}, map[string]string{"self/mountinfo": mountLine("8:1", "/", "/media/ada/WD", "ext4") + own})
		want := strings.Fields(own)[4]
		r.disks["/media/ada/WD"], r.disks[want] = half(), half()
		if got := mounts(r.after(t, 15*time.Second).Disks); !slices.Equal(got, []string{want}) {
			t.Errorf("mounts = %q, want %q", got, want)
		}
	}
}

func TestFR_AGENT_04_NamesThatCollideAfterCleaningAreReportedOnce(t *testing.T) {
	long := "/" + strings.Repeat("x", 300)
	info := mountLine("8:1", "/", "/bad\xff", "ext4") + mountLine("8:2", "/", "/bad\xfe", "ext4") +
		mountLine("8:3", "/", long+"a", "ext4") + mountLine("8:4", "/", long+"b", "ext4")
	r := newRig(t, Options{}, map[string]string{"self/mountinfo": info})
	for _, p := range []string{"/bad\xff", "/bad\xfe", long + "a", long + "b"} {
		r.disks[p] = half()
	}
	if got, want := mounts(r.sample(t).Disks), []string{"/bad\uFFFD", long[:255]}; !slices.Equal(got, want) {
		t.Fatalf("mounts = %q, want %q", got, want)
	}
}

func TestFR_AGENT_04_FailingMountsShareOneBoundedWarning(t *testing.T) {
	r := newRig(t, Options{}, complete())
	var sources int
	for i := range 130 {
		var info strings.Builder
		for j := range 200 {
			info.WriteString(mountLine(fmt.Sprintf("8:%d", j), "/", fmt.Sprintf("/pods/%d-%d", i, j), "ext4"))
		}
		r.write(t, "self/mountinfo", info.String())
		r.after(t, time.Minute)
		if i == 0 {
			sources = len(r.warned)
		}
	}
	if len(r.warned) != sources {
		t.Fatalf("warning keys grew from %d to %d", sources, len(r.warned))
	}
	var statfs []string
	for line := range strings.Lines(r.log.String()) {
		if strings.Contains(line, "source=statfs ") {
			statfs = append(statfs, line)
		}
	}
	if len(statfs) != 3 {
		t.Fatalf("%d statfs warnings in 130 minutes", len(statfs))
	}
	if !strings.Contains(statfs[0], "200 mounts") || !strings.Contains(statfs[0], "/pods/0-0") || len(statfs[0]) > 1500 {
		t.Fatalf("warning of %d bytes: %s", len(statfs[0]), statfs[0])
	}
}

func TestFR_AGENT_04_DiskSizesFollowDf(t *testing.T) {
	r := newRig(t, Options{}, map[string]string{"self/mountinfo": mountLine("8:1", "/", "/", "ext4") + mountLine("0:50", "/", "/nfs", "nfs4") + mountLine("8:9", "/", "/broken", "ext4")})
	r.disks["/"] = vfs{4096, 4096, 1000, 300, 250}
	r.disks["/nfs"] = vfs{1048576, 4096, 1000, 300, 250}
	r.disks["/broken"] = vfs{4096, 4096, 10, 20, 20}
	d := r.sample(t).Disks
	want := `[{"mount":"/","total_bytes":4096000,"used_bytes":2867200,"free_bytes":1024000},{"mount":"/nfs","total_bytes":4096000,"used_bytes":2867200,"free_bytes":1024000}]`
	if show(d) != want {
		t.Fatalf("disks = %s, want %s", show(d), want)
	}
}

func TestFR_AGENT_04_AtMostSixteenFullestMounts(t *testing.T) {
	var info strings.Builder
	r := newRig(t, Options{}, nil)
	for i := range 20 {
		path := fmt.Sprintf("/d%02d", i)
		info.WriteString(mountLine(fmt.Sprintf("8:%d", i), "/", path, "ext4"))
		r.disks[path] = vfs{4096, 4096, 100, 100 - int64(i), 100 - int64(i)}
	}
	info.WriteString(mountLine("9:0", "/", "/", "ext4"))
	r.disks["/"] = vfs{4096, 4096, 100, 100, 100}
	r.write(t, "self/mountinfo", info.String())
	got := mounts(r.sample(t).Disks)
	if len(got) != proto.MaxDisks || got[0] != "/" || got[1] != "/d05" || got[15] != "/d19" {
		t.Fatalf("mounts = %q, want / and the 15 fullest, /d05 to /d19, sorted by name", got)
	}
}

func TestFR_AGENT_04_L10_3_AMountThatWasCleanedStaysReportedForHalfAnHour(t *testing.T) {
	var info strings.Builder
	r := newRig(t, Options{}, nil)
	full := func(path string, used int64) { r.disks[path] = vfs{4096, 4096, 100, 100 - used, 100 - used} }
	for i := range 17 {
		path := fmt.Sprintf("/srv/%02d", i)
		info.WriteString(mountLine(fmt.Sprintf("8:%d", i), "/", path, "ext4"))
		full(path, 30+int64(i))
	}
	info.WriteString(mountLine("9:0", "/", "/data", "ext4"))
	r.write(t, "self/mountinfo", info.String())
	reported := func() bool {
		r.clock.Advance(time.Minute)
		return slices.Contains(mounts(r.sample(t).Disks), "/data")
	}
	full("/data", 100)
	if !reported() {
		t.Fatal("a full disk is not reported")
	}
	full("/data", 90)
	reported()
	full("/data", 5)
	for minute := 3; minute <= 31; minute++ {
		if !reported() {
			t.Fatal("dropped in minute", minute, "of the half hour after it was 90 percent full")
		}
	}
	if !reported() {
		t.Fatal("dropped exactly half an hour after its last high reading")
	}
	if reported() {
		t.Error("still reported after the half hour")
	}
}

func TestFR_AGENT_04_L10_3_AClockSetBackDoesNotKeepAnOldPeakForHours(t *testing.T) {
	r := newRig(t, Options{}, map[string]string{"self/mountinfo": mountLine("9:0", "/", "/data", "ext4")})
	for _, used := range []int64{100, 5} {
		r.disks["/data"] = vfs{4096, 4096, 100, 100 - used, 100 - used}
		r.sample(t)
		r.clock.Jump(-9 * time.Hour)
	}
	r.sample(t)
	if kept := r.recent["/data"]; len(kept) != 1 || kept[0].used != 0.05 {
		t.Error("a reading from before the clock was set back is still the peak", kept)
	}
	r.write(t, "self/mountinfo", mountLine("9:1", "/", "/other", "ext4"))
	r.disks["/other"] = vfs{4096, 4096, 100, 50, 50}
	r.clock.Advance(31 * time.Minute)
	r.sample(t)
	if _, held := r.recent["/data"]; held || len(r.recent) != 1 {
		t.Error("a mount that is gone is remembered for ever", r.recent)
	}
}

func TestFR_AGENT_04_L10_5_TheMountsAreRankedAsDfShowsThem(t *testing.T) {
	var info strings.Builder
	r := newRig(t, Options{}, nil)
	for i := range 16 {
		path := fmt.Sprintf("/d%02d", i)
		info.WriteString(mountLine(fmt.Sprintf("8:%d", i), "/", path, "ext4"))
		r.disks[path] = vfs{4096, 4096, 100, 50, 50}
	}
	info.WriteString(mountLine("9:0", "/", "/reserved", "ext4"))
	r.disks["/reserved"] = vfs{4096, 4096, 100, 60, 0}
	r.write(t, "self/mountinfo", info.String())
	if got := mounts(r.sample(t).Disks); !slices.Contains(got, "/reserved") {
		t.Error("a disk with nothing left to write is dropped for half empty ones", got)
	}
}

func TestFR_AGENT_04_HungMountDoesNotHoldTheSample(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := mountLine("8:1", "/", "/", "ext4") + mountLine("0:50", "/", "/dead", "nfs4") + mountLine("8:2", "/", "/z", "ext4")
		r := newRig(t, Options{}, map[string]string{"self/mountinfo": info, "loadavg": "1.00 1.00 1.00 1/1 1\n"})
		r.disks["/"], r.disks["/z"] = half(), half()
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		var stuck atomic.Int32
		fake := r.statfs
		r.statfs = func(path string, st *syscall.Statfs_t) error {
			if path == "/dead" {
				stuck.Add(1)
				<-release
				return syscall.EIO
			}
			return fake(path, st)
		}
		collect := func() {
			t.Helper()
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			r.clock.Advance(15 * time.Second)
			s := r.Collect(ctx)
			if s.Load1 == nil || !slices.Equal(mounts(s.Disks), []string{"/", "/z"}) {
				t.Fatalf("sample = %s", show(s))
			}
		}
		for range 51 {
			collect()
		}
		if n := stuck.Load(); n != 1 {
			t.Fatalf("%d statfs calls wait on the hung mount", n)
		}
		if n := strings.Count(r.log.String(), "/dead"); n != 1 {
			t.Fatalf("%d warnings for the hung mount:\n%s", n, r.log)
		}
		unblock()
		synctest.Wait()
		r.statfs = fake
		r.disks["/dead"] = half()
		if got := mounts(r.after(t, 15*time.Second).Disks); !slices.Equal(got, []string{"/", "/dead", "/z"}) {
			t.Fatalf("mounts after the hang = %q", got)
		}
	})
}

func TestFR_AGENT_04_FinishedMountSurvivesAnExpiredDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := make(chan statResult, 1)
	for range 100 {
		result <- statResult{}
		if _, ok := await(ctx, result); !ok {
			t.Fatal("a ready result was dropped")
		}
	}
}

func TestFR_AGENT_04_NewFilesystemOnAHungPathIsReported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, Options{}, map[string]string{"self/mountinfo": mountLine("0:50", "/", "/data", "nfs4")})
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		var calls atomic.Int32
		r.statfs = func(_ string, st *syscall.Statfs_t) error {
			if calls.Add(1) == 1 {
				<-release
			} else {
				time.Sleep(time.Second)
			}
			st.Frsize, st.Blocks = 4096, 1000
			return nil
		}
		collect := func() []string { return mounts(r.after(t, 15*time.Second).Disks) }
		if got := collect(); len(got) != 0 {
			t.Fatalf("hung mount reported: %q", got)
		}
		r.write(t, "self/mountinfo", mountLine("8:1", "/", "/data", "ext4"))
		if got := collect(); !slices.Equal(got, []string{"/data"}) {
			t.Fatalf("mounts = %q", got)
		}
		r.write(t, "self/mountinfo", mountLine("8:2", "/", "/other", "ext4"))
		unblock()
		synctest.Wait()
		collect()
		if len(r.pending) != 0 {
			t.Fatalf("the answer of the gone filesystem is still awaited: %v", r.pending)
		}
	})
}

func TestFR_AGENT_04_HungMountUsesItsOwnDeadline(t *testing.T) {
	r := newRig(t, Options{}, map[string]string{"self/mountinfo": mountLine("0:50", "/", "/dead", "nfs4")})
	release := make(chan struct{})
	defer close(release)
	r.statfs = func(string, *syscall.Statfs_t) error {
		<-release
		return nil
	}
	start := time.Now()
	r.Collect(context.Background())
	if took := time.Since(start); took < statfsTimeout || took > statfsTimeout+3*time.Second {
		t.Fatalf("Collect took %v", took)
	}
}

func complete() map[string]string {
	return map[string]string{
		"stat":           cpuline(1, 1, 1, 1),
		"meminfo":        "MemTotal: 100 kB\nMemAvailable: 40 kB\nSwapTotal: 10 kB\nSwapFree: 4 kB\n",
		"loadavg":        "0.10 0.20 0.30 1/1 1\n",
		"uptime":         "12.90 1.00\n",
		"net/dev":        netdev("eth0", 1, 1),
		"self/mountinfo": mountLine("8:1", "/", "/", "ext4"),
	}
}

func filled(s proto.Sample) map[string]bool {
	return map[string]bool{
		"stat":           s.CPUPct != nil,
		"meminfo":        s.MemTotalBytes != nil && s.MemAvailableBytes != nil && s.SwapTotalBytes != nil && s.SwapUsedBytes != nil,
		"loadavg":        s.Load1 != nil && s.Load5 != nil && s.Load15 != nil,
		"uptime":         s.UptimeSeconds != nil,
		"net/dev":        s.NetRxBps != nil && s.NetTxBps != nil,
		"self/mountinfo": len(s.Disks) == 1,
	}
}

func TestFR_AGENT_04_UnreadableProcFileOnlyNullsItsFields(t *testing.T) {
	damage := map[string]func(t *testing.T, path, body string){
		"missing":    func(t *testing.T, path, _ string) { must(t, os.Remove(path)) },
		"empty":      func(t *testing.T, path, _ string) { must(t, os.WriteFile(path, nil, 0o644)) },
		"truncated":  func(t *testing.T, path, body string) { must(t, os.WriteFile(path, []byte(body[:5]), 0o644)) },
		"garbage":    func(t *testing.T, path, _ string) { must(t, os.WriteFile(path, []byte("x y z\n\xff\n: :\n"), 0o644)) },
		"unreadable": func(t *testing.T, path, _ string) { must(t, errors.Join(os.Remove(path), os.Mkdir(path, 0o755))) },
	}
	for file, body := range complete() {
		for how, harm := range damage {
			t.Run(file+" "+how, func(t *testing.T) {
				r := newRig(t, Options{}, complete())
				r.disks["/"] = half()
				harm(t, filepath.Join(r.proc, file), body)
				for i := range 5 {
					if i > 0 {
						r.clock.Advance(15 * time.Second)
					}
					if file != "stat" {
						r.write(t, "stat", cpuline(1+i, 1, 1+i, 1))
					}
					s := r.sample(t)
					if i == 0 {
						continue
					}
					for name, ok := range filled(s) {
						if ok == (name == file) {
							t.Fatalf("%s filled=%v in %s", name, ok, show(s))
						}
					}
				}
				if n := strings.Count(r.log.String(), "level=WARN"); n != 1 {
					t.Fatalf("%d warnings in five samples:\n%s", n, r.log)
				}
				r.clock.Advance(time.Hour)
				r.sample(t)
				if n := strings.Count(r.log.String(), "level=WARN"); n != 2 {
					t.Fatalf("%d warnings after an hour:\n%s", n, r.log)
				}
			})
		}
	}
}

func TestFR_AGENT_04_ProcFailingBetweenTwoGoodReadings(t *testing.T) {
	r := newRig(t, Options{}, complete())
	r.sample(t)
	for file, body := range complete() {
		must(t, os.Remove(filepath.Join(r.proc, file)))
		r.after(t, 15*time.Second)
		r.write(t, file, body)
		r.after(t, 15*time.Second)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestFR_AGENT_04_MemoryValues(t *testing.T) {
	r := newRig(t, Options{}, complete())
	s := r.sample(t)
	got := show([]*int64{s.MemTotalBytes, s.MemAvailableBytes, s.SwapTotalBytes, s.SwapUsedBytes, s.UptimeSeconds})
	if got != "[102400,40960,10240,6144,12]" {
		t.Fatalf("got %s", got)
	}
	r.write(t, "meminfo", "MemTotal: 100 kB\nMemAvailable: 101 kB\nSwapTotal: 0 kB\nSwapFree: 0 kB\n")
	s = r.after(t, time.Second)
	if s.MemAvailableBytes != nil || show(s.SwapUsedBytes) != "0" {
		t.Fatalf("got %s", show(s))
	}
	r.write(t, "meminfo", "MemTotal: 100 kB\nMemAvailable: 40 kB\nSwapTotal: 4 kB\nSwapFree: 10 kB\n")
	if s = r.after(t, time.Second); s.SwapUsedBytes != nil {
		t.Fatalf("got %s", show(s))
	}
}

func TestFR_AGENT_04_HostRootNamesMountsAsTheHost(t *testing.T) {
	info := mountLine("0:60", "/", "/", "overlay") +
		mountLine("8:1", "/", "/host/root", "ext4") +
		mountLine("8:2", "/", `/host/root/mnt/a\040b`, "ext4") +
		mountLine("8:3", "/", "/host/rootless", "ext4") +
		mountLine("8:4", "/", "/data", "ext4")
	r := newRig(t, Options{RootFS: "/host/root/"}, map[string]string{"self/mountinfo": info})
	for _, p := range []string{"/", "/data", "/host/rootless", "/host/root", "/host/root/mnt/a b"} {
		r.disks[p] = half()
	}
	if got := mounts(r.sample(t).Disks); !slices.Equal(got, []string{"/", "/mnt/a b"}) {
		t.Fatalf("mounts = %q", got)
	}
}

func TestFR_AGENT_04_HostPathsAreDetected(t *testing.T) {
	dir := t.TempDir()
	if got := detect(dir, "/fallback"); got != dir {
		t.Fatalf("existing directory: %q", got)
	}
	if got := detect(filepath.Join(dir, "none"), "/fallback"); got != "/fallback" {
		t.Fatalf("missing directory: %q", got)
	}
	c := New(Options{ProcRoot: "/p", RootFS: "/r/", SysRoot: "/s"})
	if c.ProcRoot != "/p" || c.RootFS != "/r" || c.SysRoot != "/s" {
		t.Fatalf("overrides lost: %+v", c.Options)
	}
}

func TestFR_AGENT_04_TimestampsStrictlyIncrease(t *testing.T) {
	r := newRig(t, Options{}, nil)
	r.clock.Advance(700 * time.Millisecond)
	prev := r.sample(t)
	if !prev.TS.Equal(epoch) || prev.TS.Location() != time.UTC {
		t.Fatalf("ts = %v", prev.TS)
	}
	for _, step := range []time.Duration{0, 200 * time.Millisecond, time.Second, -time.Second, 3 * time.Hour, -2 * time.Second} {
		s := r.after(t, step)
		if !s.TS.After(prev.TS) || s.TS.Nanosecond() != 0 {
			t.Fatalf("after %v: ts %v follows %v", step, s.TS, prev.TS)
		}
		prev = s
	}
}

func TestFR_AGENT_04_TimestampFollowsTheClockAfterALargeStepBack(t *testing.T) {
	for _, tc := range []struct{ back, want time.Duration }{
		{5 * time.Second, time.Second},
		{60 * time.Second, time.Second},
		{61 * time.Second, -61 * time.Second},
		{7 * time.Hour, -7 * time.Hour},
	} {
		t.Run(tc.back.String(), func(t *testing.T) {
			r := newRig(t, Options{}, nil)
			r.sample(t)
			got := r.after(t, -tc.back).TS
			if want := epoch.Add(tc.want); !got.Equal(want) {
				t.Fatalf("ts = %v, want %v", got, want)
			}
			if next := r.after(t, 2*time.Minute).TS; !next.Equal(epoch.Add(2*time.Minute - tc.back)) {
				t.Fatalf("next ts = %v", next)
			}
		})
	}
}

func openFiles(t testing.TB) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func hostCollector() *Collector {
	return New(Options{Clock: clock.NewFake(epoch), Log: slog.New(slog.DiscardHandler)})
}

func TestFR_AGENT_10_CollectLeaksNoDescriptors(t *testing.T) {
	c := hostCollector()
	c.Collect(context.Background())
	files, goroutines := openFiles(t), runtime.NumGoroutine()
	for range 1000 {
		c.Collect(context.Background())
	}
	if got := openFiles(t); got > files {
		t.Fatalf("descriptors grew from %d to %d", files, got)
	}
	for deadline := time.Now().Add(10 * time.Second); runtime.NumGoroutine() > goroutines; runtime.Gosched() {
		if time.Now().After(deadline) {
			t.Fatalf("goroutines grew from %d to %d", goroutines, runtime.NumGoroutine())
		}
	}
}

func BenchmarkCollect(b *testing.B) {
	c := hostCollector()
	c.Collect(context.Background())
	files := openFiles(b)
	b.ReportAllocs()
	for b.Loop() {
		c.Collect(context.Background())
	}
	b.ReportMetric(float64(openFiles(b)-files), "leaked-fds")
}
