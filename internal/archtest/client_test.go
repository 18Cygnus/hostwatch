package archtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestCI_ARY157_OnlyAChangeOfTheClientAloneSkipsTheHub(t *testing.T) {
	script, err := filepath.Abs("../../scripts/hub-changed")
	if err != nil {
		t.Fatal(err)
	}
	origin, clone := t.TempDir(), filepath.Join(t.TempDir(), "clone")
	run := func(dir, name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(name, args, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name string) {
		t.Helper()
		path := filepath.Join(origin, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name+" of some length, so that git sees a moved file\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func() string {
		t.Helper()
		run(origin, "git", "add", "-A")
		run(origin, "git", "commit", "-q", "--allow-empty", "-m", "x")
		return run(origin, "git", "rev-parse", "HEAD")
	}
	run(origin, "git", "init", "-q", "-b", "main")
	write("internal/a.go")
	write("client/a.rs")
	first := commit()
	changed := func(base string) string {
		t.Helper()
		if err := os.RemoveAll(clone); err != nil {
			t.Fatal(err)
		}
		run(origin, "git", "clone", "-q", "--depth=1", "file://"+origin, clone)
		return run(clone, script, base)
	}
	if got := changed(first); got != "hub=true" {
		t.Errorf("no change at all: %s", got)
	}
	base := first
	for _, step := range []struct {
		name   string
		change func()
		want   string
	}{
		{"client alone", func() { write("client/b.rs"); write("client/hw-core/c.rs") }, "hub=false"},
		{"hub alone", func() { write("internal/b.go") }, "hub=true"},
		{"both", func() { write("internal/c.go"); write("client/d.rs") }, "hub=true"},
		{"a name that starts like the client", func() { write("client.go"); write("clients/a.go") }, "hub=true"},
		{"a folder named client elsewhere", func() { write("internal/agent/client/a.go") }, "hub=true"},
		{"a Go file in the folder of the client, which ./... finds", func() { write("client/tool.go") }, "hub=true"},
		{"the contract", func() { write("spec/openapi.yaml") }, "hub=true"},
		{"the workflow of the client", func() { write(".github/workflows/client.yml") }, "hub=true"},
		{"a file moved from the hub to the client", func() { run(origin, "git", "mv", "internal/a.go", "client/moved.go") }, "hub=true"},
	} {
		step.change()
		next := commit()
		if got := changed(base); got != step.want {
			t.Errorf("%s: %s", step.name, got)
		}
		base = next
	}
	write("client/e.rs")
	commit()
	if got := changed(first); got != "hub=true" {
		t.Errorf("a push whose last commit is the client alone: %s", got)
	}
	for _, unknown := range []string{"", strings.Repeat("0", 40), strings.Repeat("a", 40)} {
		if got := changed(unknown); got != "hub=true" {
			t.Errorf("base %q: %s", unknown, got)
		}
	}
}

func TestCI_ARY157_TheRequiredCheckAnswersWhetherTheHubRanOrNot(t *testing.T) {
	jobs := ciJobs(t)
	for name, job := range jobs {
		if name != "changes" && name != "check" && !strings.Contains(job, "    needs: [changes]\n    if: needs.changes.outputs.hub == 'true'\n") {
			t.Errorf("%s does not wait for the list of changes", name)
		}
	}
	const base = "BASE: ${{ github.ref == 'refs/heads/main' && github.event.before || github.base_ref == 'main' && github.event.pull_request.base.sha || '' }}\n"
	if !strings.Contains(jobs["changes"], base) {
		t.Error("something else than a push to main or a pull request into main can skip the tests of the hub")
	}
	_, body, ok := strings.Cut(jobs["check"], "run: |\n")
	if !ok {
		t.Fatal("check runs no script")
	}
	for _, c := range []struct {
		hub, results string
		passes       bool
	}{
		{"true", "success success success", true},
		{"false", "success skipped skipped", true},
		{"true", "success failure success", false},
		{"true", "success skipped success", false},
		{"true", "success cancelled success", false},
		{"", "failure skipped skipped", false},
		{"", "success skipped skipped", false},
		{"", "cancelled skipped skipped", false},
		{"false", "failure skipped skipped", false},
	} {
		cmd := exec.Command("bash", "-e", "-c", body)
		cmd.Env = append(os.Environ(), "HUB="+c.hub, "RESULTS="+c.results)
		if err := cmd.Run(); (err == nil) != c.passes {
			t.Errorf("hub=%q with %q: %v", c.hub, c.results, err)
		}
	}
}

func TestCI_ARY157_TheClientRunsForItsOwnPathsAndStaysOutOfTheImages(t *testing.T) {
	_, on, _ := strings.Cut(repoFile(t, ".github/workflows/client.yml"), "\non:\n")
	on, _, _ = strings.Cut(on, "\npermissions:")
	const want = "  push:\n    branches: [main]\n    paths: &paths\n      - client/**\n      - spec/openapi.yaml\n      - .github/workflows/client.yml\n  pull_request:\n    paths: *paths\n"
	if on != want {
		t.Errorf("client.yml is triggered by\n%s", on)
	}
	if !regexp.MustCompile(`(?m)^client$`).MatchString(repoFile(t, ".dockerignore")) {
		t.Error("the client enters the build of the images")
	}
}
