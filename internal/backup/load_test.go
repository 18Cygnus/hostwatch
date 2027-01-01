package backup

import (
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"
)

const measuring = "HW_BACKUP_MEASURING"

func memory(t testing.TB, field string) (kilobytes int) {
	t.Helper()
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(status)) {
		if rest, ok := strings.CutPrefix(line, field+":"); ok {
			kilobytes, _ = strconv.Atoi(strings.Fields(rest)[0])
		}
	}
	return kilobytes
}

func TestNFR_09_FR_BACKUP_02_3_B1_07_TheCostOfABackup(t *testing.T) {
	if data := os.Getenv(measuring); data != "" {
		w := &world{t: t, data: data, clock: newWorld(t).clock, log: &text{}}
		w.open()
		writeThrough(w, 10*time.Millisecond, func() { time.Sleep(time.Second) })
		debug.FreeOSMemory()
		if err := os.WriteFile("/proc/self/clear_refs", []byte("5"), 0); err != nil {
			t.Fatal(err)
		}
		before := memory(t, "VmRSS")
		start := time.Now()
		writes, slowest, disk := writeThrough(w, 10*time.Millisecond, func() { w.must(w.backup()) })
		fmt.Printf("backup took %v, %d writes, slowest %v, beside the database %v, RSS %d kB before, peak %d kB higher, archive %d bytes\n",
			time.Since(start).Round(time.Millisecond), writes, slowest, disk, before, memory(t, "VmHWM")-before, *w.last().SizeBytes)
		if slowest > disk+time.Second || memory(t, "VmHWM")-before > 30<<10 {
			t.Fatal("over budget")
		}
		return
	}
	megabytes := setting("HW_BACKUP_LOAD", 0)
	if megabytes == 0 {
		t.Skip("set HW_BACKUP_LOAD to the database size in MiB")
	}
	w := newWorld(t)
	grow(w, megabytes)
	w.stop()
	for range 3 {
		cmd := exec.Command(os.Args[0], "-test.run=TheCostOfABackup", "-test.v")
		cmd.Env = append(os.Environ(), measuring+"="+w.data)
		out, err := cmd.CombinedOutput()
		t.Log(string(out))
		if err != nil {
			t.Fatal(err)
		}
	}
}
