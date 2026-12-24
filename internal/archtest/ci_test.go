package archtest

import (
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
	_, body, ok := strings.Cut(repoFile(t, ".github/workflows/ci.yml"), "\njobs:\n")
	if !ok {
		t.Fatal("ci.yml has no jobs")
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
		if strings.Contains(file, "workflows") && (!strings.Contains(text, "\npermissions:\n  contents: read\n") || regexp.MustCompile(`: write\b|write-all`).MatchString(text)) {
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

func TestCI_R0_09_BlockedUnshareStopsWithOneLineNamingTheWayOut(t *testing.T) {
	makeOffline := func(args ...string) (string, error) {
		cmd := exec.Command("make", append([]string{"-s", "GO=true"}, args...)...)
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
		if out, err := makeOffline(target, "OFFLINE="); err != nil || out != "" {
			t.Errorf("%s without a namespace: %v %q", target, err, out)
		}
	}
}
