//go:build !race

package auth

import (
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestFR_AUTH_05_S1_08_BurstPeakRSS(t *testing.T) {
	h := hasher()
	phc, err := h.HashPassword(t.Context(), password)
	if err != nil {
		t.Fatal(err)
	}
	status := func(field string) int {
		data, err := os.ReadFile("/proc/self/status")
		if err != nil {
			t.Fatal(err)
		}
		_, rest, _ := strings.Cut(string(data), field+":")
		kib, err := strconv.Atoi(strings.Fields(rest)[0])
		if err != nil {
			t.Fatal(err)
		}
		return kib
	}
	debug.FreeOSMemory()
	if err := os.WriteFile("/proc/self/clear_refs", []byte("5"), 0); err != nil {
		t.Skip("cannot reset the RSS peak: ", err)
	}
	baseline := status("VmRSS")
	for range 20 {
		for _, n := range []int{2, 3, 6} {
			var wg sync.WaitGroup
			for range n {
				wg.Go(func() {
					if ok, err := h.verify(t.Context(), password, phc); !ok || err != nil {
						t.Error(ok, err)
					}
				})
			}
			wg.Wait()
		}
	}
	over := status("VmHWM") - baseline
	t.Logf("peak RSS above baseline: %d KiB", over)
	if over > 45*1024 {
		t.Fatalf("peak RSS is %d KiB above the baseline", over)
	}
}
