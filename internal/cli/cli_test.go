package cli

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/proto"
)

func TestNFR_19_VersionPrintsVersionAndProtocol(t *testing.T) {
	for _, arg := range []string{"--version", "version"} {
		var out, errb bytes.Buffer
		if code := Run([]string{arg}, &out, &errb); code != 0 {
			t.Fatalf("%s: exit %d", arg, code)
		}
		if got, want := out.String(), "hostwatch dev protocol_version=1\n"; got != want {
			t.Fatalf("%s: stdout %q, want %q", arg, got, want)
		}
	}
}

func TestUnknownArgsExitTwo(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Run([]string{"nope"}, &out, &errb); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if out.Len() != 0 || errb.Len() == 0 {
		t.Fatalf("stdout %q stderr %q", out.String(), errb.String())
	}
}

func TestFR_AGENT_04_CollectOncePrintsOneSample(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"proc/loadavg":        "0.50 0.40 0.30 1/1 1\n",
		"proc/net/dev":        "eth9: 1 1 0 0 0 0 0 0 1 1 0 0 0 0 0 0\n",
		"proc/self/mountinfo": "1 1 8:1 / " + root + " rw - ext4 src rw\n",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HW_PROC_ROOT", filepath.Join(root, "proc"))
	t.Setenv("HW_ROOT_FS", root)
	t.Setenv("HW_NET_IFACES", "eth9")
	var out, errb bytes.Buffer
	if code := Run([]string{"agent", "collect", "--once"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	var sample proto.Sample
	if err := json.Unmarshal(out.Bytes(), &sample); err != nil {
		t.Fatalf("stdout %q: %v", out.String(), err)
	}
	if strings.Count(out.String(), "\n") != 1 || sample.Load1 == nil || *sample.Load1 != 0.5 || len(sample.Disks) != 1 || sample.Disks[0].Mount != "/" {
		t.Fatalf("stdout %q", out.String())
	}
	for _, absent := range []string{"interval_seconds", "cpu_pct", "net_rx_bps", "net_tx_bps"} {
		if strings.Contains(out.String(), absent) {
			t.Fatalf("first sample carries %s: %s", absent, out.String())
		}
	}
	if !strings.Contains(errb.String(), "level=WARN") {
		t.Fatalf("stderr %q", errb.String())
	}
}

func TestAgentCommandsNeedCollectOnce(t *testing.T) {
	for _, args := range [][]string{{"agent"}, {"agent", "collect"}, {"agent", "run"}, {"agent", "collect", "--once", "x"}} {
		var out, errb bytes.Buffer
		if code := Run(args, &out, &errb); code != 2 || out.Len() != 0 {
			t.Fatalf("%v: exit %d stdout %q", args, code, out.String())
		}
	}
}
