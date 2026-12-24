package cli

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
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
		if got, want := out.String(), "hw dev protocol_version=1\n"; got != want {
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

func TestAgentUnknownCommandsExitTwoWithoutEchoingArguments(t *testing.T) {
	for _, args := range [][]string{
		{"agent"}, {"agent", "collect"}, {"agent", "collect", "--once", "x"}, {"agent", "nope"}, {"agent", "version", "x"},
		{"agent", "run", "hwe_TESTSTRAY"}, {"agent", "run", "--force"}, {"agent", "run", "--tokn=hwe_TESTSTRAY"},
		{"agent", "status", "--wait=hwe_TESTSTRAY"},
	} {
		var out, errb bytes.Buffer
		if code := Run(args, &out, &errb); code != 2 || out.Len() != 0 || strings.Contains(errb.String(), "hwe_") {
			t.Fatalf("%v: exit %d stdout %q stderr %q", args, code, out.String(), errb.String())
		}
	}
}

func TestFR_AGENT_01_AC_AGENT_24_HelpListsEveryOptionAndNoTLSSwitch(t *testing.T) {
	t.Setenv("HW_TOKEN", "hwe_TESTFROMENV")
	for _, args := range [][]string{{"agent", "--help"}, {"agent", "-h"}, {"agent", "help"}, {"agent", "run", "--help"}, {"agent", "enroll", "-h"}} {
		var out, errb bytes.Buffer
		if code := Run(args, &out, &errb); code != 0 {
			t.Fatalf("%v: exit %d %s", args, code, errb.String())
		}
		text := out.String()
		for _, option := range []string{"-hub", "-token", "-interval", "-name", "-provider", "-region", "-group", "-creds-file", "-allow-insecure-http"} {
			if !strings.Contains(text, "  "+option) {
				t.Fatalf("%v: help lacks %s:\n%s", args, option, text)
			}
		}
		if len(args) == 2 && (!strings.Contains(text, "  -force") || !strings.Contains(text, "  -wait")) {
			t.Fatal(text)
		}
		if lower := strings.ToLower(text); strings.Contains(lower, "tls") || strings.Contains(lower, "verif") || strings.Contains(lower, "cert") || strings.Contains(text, "hwe_") {
			t.Fatal(text)
		}
	}
}

func TestFR_AGENT_01_ConfigurationComesFromFlagsThenEnvironment(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "credentials.json")
	t.Setenv("HW_CREDS_FILE", missing)
	for _, c := range []struct {
		env    map[string]string
		args   []string
		code   int
		stderr string
	}{
		{args: []string{"status"}, code: 4},
		{args: []string{"run"}, code: 78, stderr: "not enrolled"},
		{env: map[string]string{"HW_HUB_URL": "http://hub.example.net"}, args: []string{"run"}, code: 78, stderr: "https"},
		{env: map[string]string{"HW_HUB_URL": "http://hub.example.net", "HW_ALLOW_INSECURE_HTTP": "1"}, args: []string{"run"}, code: 78, stderr: "not enrolled"},
		{env: map[string]string{"HW_HUB_URL": "http://hub.example.net"}, args: []string{"run", "--hub", "https://hub.example.net"}, code: 78, stderr: "not enrolled"},
		{env: map[string]string{"HW_INTERVAL": "9"}, args: []string{"run"}, code: 78, stderr: "10 to 60"},
		{env: map[string]string{"HW_INTERVAL": "9"}, args: []string{"run", "--interval", "20"}, code: 78, stderr: "not enrolled"},
		{args: []string{"run", "--interval", "61"}, code: 78, stderr: "10 to 60"},
		{args: []string{"run", "--interval", "15s"}, code: 78, stderr: "10 to 60"},
		{env: map[string]string{"HW_LOG_LEVEL": "loud"}, args: []string{"run"}, code: 78, stderr: "HW_LOG_LEVEL"},
		{args: []string{"enroll"}, code: 78, stderr: "--token"},
		{env: map[string]string{"HW_CREDS_FILE": "/dev/null/no"}, args: []string{"enroll", "--creds-file", missing, "--force"}, code: 78, stderr: "--token"},
	} {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			for name, value := range c.env {
				t.Setenv(name, value)
			}
			var out, errb bytes.Buffer
			if code := Run(append([]string{"agent"}, c.args...), &out, &errb); code != c.code || !strings.Contains(errb.String(), c.stderr) {
				t.Fatalf("exit %d stderr %q", code, errb.String())
			}
		})
	}
}

func TestFR_AGENT_06_StandardLibraryLogsStayOutOfTheAgentLog(t *testing.T) {
	defer log.SetOutput(log.Writer())
	t.Setenv("HW_CREDS_FILE", filepath.Join(t.TempDir(), "credentials.json"))
	Run([]string{"agent", "status"}, io.Discard, io.Discard)
	if log.Writer() != io.Discard {
		t.Fatal("net/http can log whatever the hub sends")
	}
}

func TestFR_AGENT_09_AgentVersionPrintsCommitAndProtocol(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Run([]string{"agent", "version"}, &out, &errb); code != 0 || !strings.HasPrefix(out.String(), "hw agent dev commit=") ||
		!strings.HasSuffix(out.String(), " protocol_version=1\n") {
		t.Fatalf("%d %q", code, out.String())
	}
}

func TestFR_AGENT_02_E1_02_ThePendingSecretIsTiedToTheMachineUnderHWRootFS(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "etc", "machine-id"), []byte("c0ffee00c0ffee00c0ffee00c0ffee00\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer hub.Close()
	t.Setenv("HW_ROOT_FS", root)
	creds := filepath.Join(t.TempDir(), "credentials.json")
	var out, errb bytes.Buffer
	code := Run([]string{"agent", "enroll", "--hub", hub.URL, "--token", "hwe_TESTTESTTEST", "--creds-file", creds, "--allow-insecure-http"}, &out, &errb)
	pending, err := os.ReadFile(creds + ".pending")
	if code != 1 || err != nil || !strings.Contains(string(pending), `"machine_id":"c0ffee00c0ffee00c0ffee00c0ffee00"`) {
		t.Fatal(code, err, string(pending), errb.String())
	}
	if strings.Contains(out.String()+errb.String(), "c0ffee00") {
		t.Fatal("the machine id is printed: ", errb.String())
	}
}
