package archtest

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestCI_EveryFuzzTargetRunsOnceAWeekForTenMinutesTogether(t *testing.T) {
	var targets []string
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for _, name := range submatches(`(?m)^func (Fuzz\w+)\(`, repoFile(t, rel)) {
			targets = append(targets, name+" ./"+filepath.Dir(rel))
		}
		return nil
	})
	if err != nil || len(targets) == 0 {
		t.Fatal(targets, err)
	}
	workflow := repoFile(t, ".github/workflows/fuzz.yml")
	var run []string
	seconds := 0
	for _, m := range regexp.MustCompile(`(?m)go test -run '\^\$' -fuzzminimizetime 5s -fuzz '\^(\w+)\$' -fuzztime (\d+)s (\S+)$`).FindAllStringSubmatch(workflow, -1) {
		run = append(run, m[1]+" "+m[3])
		n, _ := strconv.Atoi(m[2])
		seconds += n
	}
	slices.Sort(targets)
	slices.Sort(run)
	if !slices.Equal(targets, run) || seconds != 600 {
		t.Fatalf("fuzz.yml runs %q for %d seconds, the module has %q", run, seconds, targets)
	}
	if !regexp.MustCompile(`(?m)^  schedule:\n    - cron: '\d+ \d+ \* \* \d'$`).MatchString(workflow) {
		t.Error("fuzz.yml is not on a weekly schedule")
	}
}
