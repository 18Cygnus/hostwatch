package alert

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func lines(t *testing.T, path string) (out []string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(data)) {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func play(t *testing.T, steps []string, restartBefore int) []string {
	t.Helper()
	w := newWorld(t)
	for i, step := range steps {
		if i == restartBefore {
			w.restart()
		}
		w.step(step, restartBefore < 0)
	}
	return w.summary()
}

func settled(steps []string) (out []string) {
	for _, step := range steps {
		switch {
		case !strings.HasPrefix(step, "expect"):
			out = append(out, step)
		case strings.HasSuffix(step, " open") || strings.Contains(step, " resolved "):
			out = append(out, "wait 12m")
		}
	}
	return out
}

func TestFR_ALERT_04_05_07_13_14_Scenarios(t *testing.T) {
	oneGoroutine(t)
	files, err := filepath.Glob("testdata/scenarios/*.txt")
	if err != nil || len(files) == 0 {
		t.Fatal("no scenarios", err)
	}
	for _, path := range files {
		t.Run(strings.TrimSuffix(filepath.Base(path), ".txt"), func(t *testing.T) {
			t.Parallel()
			steps := lines(t, path)
			play(t, steps, -1)
		})
	}
}

func TestFR_ALERT_14_L2_02_EveryScenarioEndsTheSameWithARestartBeforeAnyStep(t *testing.T) {
	if raceBuild {
		t.Skip("one goroutine per database, so it runs once, without the race detector")
	}
	files, err := filepath.Glob("testdata/scenarios/*.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		t.Run(strings.TrimSuffix(filepath.Base(path), ".txt"), func(t *testing.T) {
			t.Parallel()
			steps := settled(lines(t, path))
			want := play(t, steps, len(steps))
			for i := range steps {
				if i > 0 {
					if got := play(t, steps, i); !slices.Equal(got, want) {
						t.Errorf("restart before step %d (%s):\n%s\nwant:\n%s", i+1, steps[i], strings.Join(got, "\n"), strings.Join(want, "\n"))
					}
				}
			}
		})
	}
}
