package archtest

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func repoFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func submatches(pattern, s string) []string {
	var out []string
	for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(s, -1) {
		out = append(out, strings.Fields(strings.ReplaceAll(m[1], ",", " "))...)
	}
	slices.Sort(out)
	return out
}

func ciJobs(t *testing.T) map[string]string {
	t.Helper()
	return workflowJobs(t, "ci.yml")
}

func workflowJobs(t *testing.T, workflow string) map[string]string {
	t.Helper()
	_, body, ok := strings.Cut(repoFile(t, ".github/workflows/"+workflow), "\njobs:\n")
	if !ok {
		t.Fatal(workflow, "has no jobs")
	}
	jobs, name := map[string]string{}, ""
	for line := range strings.Lines(body) {
		if m := regexp.MustCompile(`^  ([\w-]+):\n$`).FindStringSubmatch(line); m != nil {
			name = m[1]
		}
		jobs[name] += line
	}
	return jobs
}

func TestCI_EveryCheckTargetRunsInAJob(t *testing.T) {
	makefile := repoFile(t, "Makefile")
	ran := submatches(`(?m)run: make (.+)$`, repoFile(t, ".github/workflows/ci.yml"))
	var walk func(string)
	walk = func(target string) {
		if slices.Contains(ran, target) {
			return
		}
		rule := regexp.MustCompile(`(?m)^` + target + `:(.*)\n(\t?)`).FindStringSubmatch(makefile)
		if rule == nil || rule[2] != "" || strings.TrimSpace(rule[1]) == "" {
			t.Errorf("no job in ci.yml runs make %s", target)
			return
		}
		for _, dep := range strings.Fields(rule[1]) {
			walk(dep)
		}
	}
	walk("check")
	walk("ui-check")
	walk("sec")
}

func atRoot(t *testing.T, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "MAKEFLAGS=")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(name, args, err)
	}
	return string(out)
}

func TestCI_ShardsTestEveryPackageOnce(t *testing.T) {
	root := func(name string, args ...string) []string {
		return strings.Fields(atRoot(t, name, args...))
	}
	var sharded []string
	for _, shard := range submatches(`shard: \[(.+)\]`, ciJobs(t)["test"]) {
		args := root("make", "-s", "-n", "test-race", "TEST_SHARD="+shard)
		args = args[slices.Index(args, "-count=1")+1:]
		if len(args) == 0 {
			t.Fatalf("shard %s tests nothing", shard)
		}
		sharded = append(sharded, root("go", append([]string{"list"}, args...)...)...)
	}
	all := root("go", "list", "./...")
	slices.Sort(all)
	slices.Sort(sharded)
	if !slices.Equal(all, sharded) {
		t.Fatalf("shards test %v, the module has %v", sharded, all)
	}
}

func TestCI_TestExtraRunsEveryDevPackage(t *testing.T) {
	const files = "{{.ImportPath}}:{{.GoFiles}}{{.TestGoFiles}}{{.XTestGoFiles}}"
	plain := strings.Split(atRoot(t, "go", "list", "-f", files, "./..."), "\n")
	var tagged []string
	for _, arg := range submatches(`(?m)-tags dev (.+)$`, atRoot(t, "make", "-s", "-n", "test-extra")) {
		tagged = append(tagged, strings.Fields(atRoot(t, "go", "list", "-tags", "dev", arg))...)
	}
	for _, line := range strings.Split(atRoot(t, "go", "list", "-tags", "dev", "-f", files, "./..."), "\n") {
		if pkg, _, _ := strings.Cut(line, ":"); !slices.Contains(plain, line) && !slices.Contains(tagged, pkg) {
			t.Errorf("make test-extra does not test %s with the dev tag", pkg)
		}
	}
}

func TestCI_CheckNeedsEveryOtherJob(t *testing.T) {
	jobs := ciJobs(t)
	gate := jobs["check"]
	for _, want := range []string{"if: always()", "join(needs.*.result, ' ')", `[ "$result" = success ]`} {
		if !strings.Contains(gate, want) {
			t.Errorf("the check job lacks %s", want)
		}
	}
	delete(jobs, "check")
	var others []string
	for name := range jobs {
		others = append(others, name)
	}
	slices.Sort(others)
	if needs := submatches(`needs: \[(.+)\]`, gate); !slices.Equal(others, needs) {
		t.Fatalf("check needs %v, the other jobs are %v", needs, others)
	}
}

func TestCI_WorkflowsAreSafeForAPublicRepository(t *testing.T) {
	var files []string
	for _, pattern := range []string{"workflows/*.yml", "actions/*/action.yml"} {
		found, err := filepath.Glob(filepath.Join("..", "..", ".github", pattern))
		if err != nil || len(found) == 0 {
			t.Fatal(pattern, found, err)
		}
		files = append(files, found...)
	}
	for _, file := range files {
		text := repoFile(t, strings.TrimPrefix(file, "../../"))
		for _, use := range submatches(`uses: (\S+)`, text) {
			if !regexp.MustCompile(`^(\./.+|[^@]+@[0-9a-f]{40})$`).MatchString(use) {
				t.Errorf("%s: %s is not pinned to a commit", file, use)
			}
		}
		for _, banned := range []string{"pull_request_target", "head_ref"} {
			if strings.Contains(text, banned) {
				t.Errorf("%s: %s, which a fork controls or runs with our token", file, banned)
			}
		}
		tokens := text
		if strings.HasSuffix(file, "release.yml") {
			tokens = strings.Replace(text, workflowJobs(t, "release.yml")["publish"], "", 1)
		}
		if strings.HasSuffix(file, "codeql.yml") {
			analyze := workflowJobs(t, "codeql.yml")["analyze"]
			tokens = strings.Replace(text, analyze, strings.Replace(analyze, "security-events: write\n", "", 1), 1)
		}
		if strings.Contains(file, "workflows") && (!strings.Contains(text, "\npermissions:\n  contents: read\n") || regexp.MustCompile(`: write\b|write-all`).MatchString(tokens)) {
			t.Errorf("%s: the token must only read contents", file)
		}
		script := -1
		for line := range strings.Lines(text) {
			key := strings.TrimLeft(line, " -")
			depth := len(line) - len(key)
			if script < 0 || depth <= script {
				script = -1
				if strings.HasPrefix(key, "run:") {
					script = depth
				}
			}
			if script >= 0 && strings.Contains(line, "${{") {
				t.Errorf("%s: an expression inside a script: %s", file, line)
			}
		}
	}
}

func TestCI_HeavyRunsOnlyByHandAsAnotherUserAndSavesNoCache(t *testing.T) {
	heavy := repoFile(t, ".github/workflows/heavy.yml")
	_, on, _ := strings.Cut(heavy, "\non:\n")
	on, _, _ = strings.Cut(on, "\npermissions:")
	if triggers := submatches(`(?m)^  (\w+):`, on); !slices.Equal(triggers, []string{"workflow_dispatch"}) {
		t.Errorf("heavy.yml is triggered by %v", triggers)
	}
	for _, banned := range []string{`uses: \./`, `actions/cache(/save)?@`} {
		if regexp.MustCompile(banned).MatchString(heavy) {
			t.Errorf("heavy.yml matches %s", banned)
		}
	}
	for _, want := range []string{"persist-credentials: false", "--uid=heavy", "--property=ProtectSystem=strict", "--expand-environment=no", `bash -eo pipefail -c "$COMMAND"`, "! -type f ! -type d -delete"} {
		if !strings.Contains(heavy, want) {
			t.Errorf("heavy.yml lacks %s", want)
		}
	}
}

func TestCI_ARY147_CodeQLScansBothLanguagesBesideCI(t *testing.T) {
	codeql := repoFile(t, ".github/workflows/codeql.yml")
	_, on, _ := strings.Cut(codeql, "\non:\n")
	on, _, _ = strings.Cut(on, "\npermissions:")
	if triggers := submatches(`(?m)^  (\w+):`, on); !slices.Equal(triggers, []string{"pull_request", "push", "schedule"}) {
		t.Errorf("codeql.yml is triggered by %v", triggers)
	}
	if !strings.Contains(on, "  push:\n    branches: [main]\n") || !regexp.MustCompile(`cron: '\d+ \d+ \* \* [0-6]'`).MatchString(on) || strings.Contains(on, "paths") {
		t.Errorf("codeql.yml does not run on every pull request, on main and weekly:\n%s", on)
	}
	analyze := workflowJobs(t, "codeql.yml")["analyze"]
	for _, want := range []string{
		"language: go\n", "language: javascript-typescript\n", "persist-credentials: false\n", "timeout-minutes: ",
		"    permissions:\n      contents: read\n      security-events: write\n",
	} {
		if !strings.Contains(analyze, want) {
			t.Errorf("the analyze job lacks %q", want)
		}
	}
	if strings.Contains(analyze, "needs:") {
		t.Error("the scan waits for another job")
	}
}

func TestCI_R0_09_BlockedUnshareStopsWithOneLineNamingTheWayOut(t *testing.T) {
	makeOffline := func(args ...string) (string, error) {
		cmd := exec.Command("make", append([]string{"-s", "GO=echo"}, args...)...)
		cmd.Dir = filepath.Join("..", "..")
		cmd.Env = append(os.Environ(), "MAKEFLAGS=")
		var stdout strings.Builder
		cmd.Stdout = &stdout
		err := cmd.Run()
		return stdout.String(), err
	}
	for _, target := range []string{"test-race", "test-extra"} {
		out, err := makeOffline(target, "OFFLINE=false")
		if err == nil || strings.Count(out, "\n") != 1 {
			t.Errorf("%s: %v %q", target, err, out)
		}
		for _, way := range []string{"kernel.apparmor_restrict_unprivileged_userns=0", "OFFLINE="} {
			if !strings.Contains(out, way) {
				t.Errorf("%s: %q does not name %s", target, out, way)
			}
		}
		if out, err := makeOffline(target, "OFFLINE="); err != nil || !strings.Contains(out, "0 tests skipped") || strings.Contains(out, "apparmor") {
			t.Errorf("%s without a namespace: %v %q", target, err, out)
		}
	}
}

func TestNFR_12_R0_04_OnlyThePublishJobCanPublish(t *testing.T) {
	release := repoFile(t, ".github/workflows/release.yml")
	_, on, _ := strings.Cut(release, "\non:\n")
	on, _, _ = strings.Cut(on, "\npermissions:")
	if !strings.Contains(on, "  push:\n    tags: ['v*']\n") || strings.Contains(on, "branches") {
		t.Errorf("release.yml is triggered by\n%s", on)
	}
	jobs := workflowJobs(t, "release.yml")
	publish := jobs["publish"]
	for _, want := range []string{
		"needs: [version, ci, build, smoke]\n",
		"if: github.event_name == 'push' && github.repository == '18Cygnus/hostwatch'\n",
		"contents: write\n", "packages: write\n", "environment: release\n",
	} {
		if !strings.Contains(publish, want) {
			t.Errorf("publish lacks %q", want)
		}
	}
	if !strings.Contains(jobs["version"], "github.repository == '18Cygnus/hostwatch' && !github.event.pull_request.head.repo.fork\n") {
		t.Errorf("a fork runs the workflow:\n%s", jobs["version"])
	}
	for name, job := range jobs {
		if name != "version" && !strings.Contains(job, "needs: [version") {
			t.Errorf("%s runs without the version job", name)
		}
		if name != "publish" && regexp.MustCompile(`docker login|skopeo login|gh release|GH_TOKEN|secrets\.`).MatchString(job) {
			t.Errorf("%s can publish:\n%s", name, job)
		}
	}
	if !strings.Contains(jobs["ci"], "uses: ./.github/workflows/ci.yml\n") || !strings.Contains(repoFile(t, ".github/workflows/ci.yml"), "\n  workflow_call:\n") {
		t.Error("the release does not run CI")
	}
}

func TestNFR_12_R0_04_OnlyAWellFormedTagOnMainIsReleased(t *testing.T) {
	script, err := filepath.Abs("../../scripts/release-version")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	run := func(name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test")
		out, err := cmd.Output()
		return string(out), err
	}
	git := func(args ...string) {
		t.Helper()
		if out, err := run("git", args...); err != nil {
			t.Fatal(args, out, err)
		}
	}
	changelog := func(versions ...string) {
		t.Helper()
		body := "# Changelog\n"
		for _, version := range versions {
			body += "\n## " + version + "\n"
		}
		if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	accepted := func(version string, tag ...string) {
		t.Helper()
		if out, err := run(script, tag...); err != nil || out != version+"\n" {
			t.Errorf("%q: %q %v", tag, out, err)
		}
	}
	refused := func(tag string) {
		t.Helper()
		if out, err := run(script, tag); err == nil || out != "" {
			t.Errorf("%q was accepted: %q", tag, out)
		}
	}
	changelog("1.2.3")
	git("init", "-q")
	git("add", "CHANGELOG.md")
	git("commit", "-qm", "main")
	git("update-ref", "refs/remotes/origin/main", "HEAD")

	accepted("1.2.3")
	for _, version := range []string{"1.2.3", "0.1.0-alpha.1", "0.1.0-alpha.10", "0.1.0-rc.1", "0.1.0-rc.10", "10.20.30"} {
		changelog(version, "0.0.1")
		accepted(version, "v"+version)
		refused(version)
		refused("v0.0.1")
		refused("v" + version + "\nx")
		refused("x\nv" + version)
		refused("v" + version + " ")
	}
	for _, tag := range []string{"v1.2", "v1.2.3.4", "v01.2.3", "v0.1.0-beta.1", "v0.1.0-alpha", "v0.1.0-alpha.0", "v1.2.3-rc", "v1.2.3-rc.0", "v1.2.3-rc1", "v1.2.3-rc.01", "v1.2.3-alpha.1-rc.1", "vdev", "v1x2x3", "xv1.2.3", "v1.2.3+build"} {
		changelog(strings.TrimPrefix(tag, "v"))
		refused(tag)
	}
	changelog("Unreleased", "0.1.0-alpha.1")
	accepted("0.1.0-alpha.1")
	refused("v0.1.0-alpha.1")
	var exit *exec.ExitError
	if _, err := run(script, "v0.1.0-alpha.1"); !errors.As(err, &exit) || !strings.Contains(string(exit.Stderr), "CHANGELOG.md starts with ## Unreleased, put the version there before tagging") {
		t.Errorf("a tag under an unreleased heading is not explained: %v", err)
	}
	for _, heading := range []string{"[Unreleased]", "unreleased", "Next"} {
		changelog(heading, "0.1.0-alpha.1")
		accepted("0.1.0-alpha.1")
		refused("v0.1.0-alpha.1")
	}
	changelog("0.1.0-alpha.2", "0.1.0-alpha.1")
	refused("v0.1.0-alpha.1")
	refused("v0.1.0-alpha.3")
	accepted("0.1.0-alpha.2", "v0.1.0-alpha.2")
	git("commit", "-q", "--allow-empty", "-m", "not merged")
	refused("v0.1.0-alpha.2")
}

func TestCI_R0_09_TestsWithNetworkSayWhatTheySkipped(t *testing.T) {
	script, err := filepath.Abs("../../scripts/test-counting-skips")
	if err != nil {
		t.Fatal(err)
	}
	fake := func(exit string) string {
		path := filepath.Join(t.TempDir(), "go")
		body := "#!/bin/sh\necho \"$@\"\ncat <<'END'\n=== RUN   TestA\n--- PASS: TestA (0.00s)\n=== RUN   TestB\n    b_test.go:1: no user namespaces\n" +
			"--- SKIP: TestB (0.00s)\n    --- SKIP: TestC/0 (0.00s)\nok  \texample.test/a\t0.1s\nEND\nexit " + exit + "\n"
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	out, err := exec.Command(script, fake("0"), "test", "./...").Output()
	if err != nil || string(out) != "ok  \texample.test/a\t0.1s\n--- SKIP: TestB (0.00s)\n    --- SKIP: TestC/0 (0.00s)\n2 tests skipped\n" {
		t.Errorf("passing: %v\n%q", err, out)
	}
	out, err = exec.Command(script, fake("3"), "test", "./...").Output()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Errorf("a failing run: %v", err)
	}
	for _, want := range []string{"test ./... -v\n", "b_test.go:1: no user namespaces", "--- SKIP: TestB", "2 tests skipped"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("a failing run hides %q:\n%s", want, out)
		}
	}
}

func TestCI_OnlyPushesToMainSaveTheGoCaches(t *testing.T) {
	action := repoFile(t, ".github/actions/go/action.yml")
	const onMain = "github.event_name == 'push' && github.ref == 'refs/heads/main'"
	for _, want := range []string{"- if: " + onMain + "\n      uses: actions/cache@", "- if: ${{ !(" + onMain + ") }}\n      uses: actions/cache/restore@"} {
		if !strings.Contains(action, want) {
			t.Errorf("the go action lacks %q", want)
		}
	}
}

func TestCI_WorkflowsRunContainerImagesByDigest(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, file := range files {
		for _, image := range submatches(`docker run (?:(?:-d|--rm|-p \S+) )*(\S+)`, repoFile(t, strings.TrimPrefix(file, "../../"))) {
			if !regexp.MustCompile(`@sha256:[0-9a-f]{64}$`).MatchString(image) {
				t.Errorf("%s runs %s without a digest", file, image)
			}
		}
	}
}
