package archtest

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type publishing struct {
	version string
	stubs   map[string]string
	changes map[string]string
}

func (p publishing) run(t *testing.T) (calls []string, output string, err error) {
	t.Helper()
	script, err := filepath.Abs("../../scripts/release-publish")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	archive := func(arch string) string { return "hostwatch_" + p.version + "_linux_" + arch + ".tar.gz" }
	files := map[string]string{
		"CHANGELOG.md":                     "# Changelog\n\n## " + p.version + "\n\nThe notes.\n\n## 0.0.1\n\nOlder.\n",
		"dist/release/" + archive("amd64"): "amd64",
		"dist/release/" + archive("arm64"): "arm64",
		"dist/release/checksums.txt": fmt.Sprintf("%x  %s\n%x  %s\n",
			sha256.Sum256([]byte("amd64")), archive("amd64"), sha256.Sum256([]byte("arm64")), archive("arm64")),
	}
	stubs := map[string]string{"skopeo": "", "gh": `case $2 in view) exit 1 ;; create) while [ "$1" != --notes-file ]; do shift; done; cat "$2" >>"$CALLS.notes" ;; esac`}
	for name, body := range p.changes {
		files[name] = body
	}
	for name, body := range p.stubs {
		stubs[name] = body
	}
	for name, body := range stubs {
		files["bin/"+name] = "#!/bin/sh\necho \"" + name + " $*\" >>\"$CALLS\"\n" + body + "\n"
	}
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(script, p.version)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "CALLS="+filepath.Join(dir, "calls"))
	out, err := cmd.CombinedOutput()
	log, _ := os.ReadFile(filepath.Join(dir, "calls"))
	notes, _ := os.ReadFile(filepath.Join(dir, "calls.notes"))
	for line := range strings.Lines(string(log)) {
		calls = append(calls, strings.TrimSpace(line))
	}
	return calls, string(out) + string(notes), err
}

func starting(calls []string, prefix string) []string {
	return slices.DeleteFunc(slices.Clone(calls), func(c string) bool { return !strings.HasPrefix(c, prefix) })
}

func TestNFR_12_R0_03_PublishCopiesTheImageArchivesThenMakesTheRelease(t *testing.T) {
	calls, out, err := publishing{version: "0.1.0-alpha.1"}.run(t)
	if err != nil {
		t.Fatal(err, out)
	}
	want := []string{
		"skopeo copy --all --preserve-digests oci-archive:dist/hostwatch.tar docker://ghcr.io/18cygnus/hostwatch:0.1.0-alpha.1",
		"skopeo copy --all --preserve-digests oci-archive:dist/hostwatch-agent.tar docker://ghcr.io/18cygnus/hostwatch-agent:0.1.0-alpha.1",
	}
	if copies := starting(calls, "skopeo "); !slices.Equal(copies, want) {
		t.Errorf("copies: %q", copies)
	}
	create := starting(calls, "gh release create ")
	if len(create) != 1 || calls[len(calls)-1] != create[0] {
		t.Fatalf("the release is made once, after the images: %q", calls)
	}
	for _, arg := range []string{"v0.1.0-alpha.1 ", " --verify-tag ", " --prerelease ", " dist/release/checksums.txt ",
		" dist/release/hostwatch_0.1.0-alpha.1_linux_amd64.tar.gz", " dist/release/hostwatch_0.1.0-alpha.1_linux_arm64.tar.gz"} {
		if !strings.Contains(create[0]+" ", arg) {
			t.Errorf("gh release create lacks %q: %s", arg, create[0])
		}
	}
	if !strings.Contains(out, "The notes.") || strings.Contains(out, "Older.") {
		t.Errorf("release notes: %q", out)
	}
	calls, out, err = publishing{version: "1.0.0"}.run(t)
	if err != nil || strings.Contains(strings.Join(calls, "\n"), "--prerelease") {
		t.Errorf("a final release is not a prerelease: %v %q %s", err, calls, out)
	}
}

func TestNFR_12_R0_04_AFailedImageCopyMakesNoRelease(t *testing.T) {
	calls, _, err := publishing{version: "0.1.0-alpha.1", stubs: map[string]string{"skopeo": `case "$*" in *hostwatch-agent*) exit 1 ;; esac`}}.run(t)
	if err == nil || len(starting(calls, "gh release create")) != 0 {
		t.Errorf("%v %q", err, calls)
	}
}

func TestNFR_12_R0_04_ThePublishJobBuildsNothing(t *testing.T) {
	jobs := workflowJobs(t, "release.yml")
	publish := jobs["publish"] + repoFile(t, "scripts/release-publish")
	for _, banned := range []string{"docker ", "docker\n", "buildx", "make ", "go test", "go build", "setup-go", "release-build", "release-images"} {
		if strings.Contains(publish, banned) {
			t.Errorf("publishing runs %q", banned)
		}
	}
	for _, use := range submatches(`uses: (\S+)`, jobs["publish"]) {
		if !strings.HasPrefix(use, "actions/checkout@") && !strings.HasPrefix(use, "actions/download-artifact@") {
			t.Errorf("publish uses %s", use)
		}
	}
	for name, want := range map[string]string{
		"build": `scripts/release-images "$VERSION"`,
		"smoke": `skopeo copy "oci-archive:dist/$name.tar"`,
	} {
		if !strings.Contains(jobs[name], want) {
			t.Errorf("%s lacks %s", name, want)
		}
	}
	if strings.Contains(jobs["smoke"], "release-images") {
		t.Error("smoke builds its own images instead of testing the archives of build")
	}
}

func TestNFR_12_R0_04_APublishedVersionIsNotPushedOver(t *testing.T) {
	answer := func(isDraft string) map[string]string {
		return map[string]string{"gh": `[ "$2" != view ] || echo ` + isDraft}
	}
	calls, out, err := publishing{version: "0.1.0-alpha.1", stubs: answer("false")}.run(t)
	if err == nil || !strings.Contains(out, "already published") || len(starting(calls, "skopeo ")) != 0 || len(starting(calls, "gh release create")) != 0 {
		t.Errorf("published: %v %q %s", err, calls, out)
	}
	if view := starting(calls, "gh release view "); !slices.Equal(view, []string{"gh release view v0.1.0-alpha.1 --json isDraft -q .isDraft"}) {
		t.Errorf("asked %q", view)
	}
	calls, out, err = publishing{version: "0.1.0-alpha.1", stubs: answer("true")}.run(t)
	if err != nil || len(starting(calls, "skopeo copy")) != 2 || len(starting(calls, "gh release create")) != 1 {
		t.Errorf("a draft that was left behind blocks the release: %v %q %s", err, calls, out)
	}
}

func TestNFR_12_R0_04_AnArchiveThatDoesNotMatchItsChecksumIsNotPublished(t *testing.T) {
	calls, out, err := publishing{version: "0.1.0-alpha.1", changes: map[string]string{"dist/release/hostwatch_0.1.0-alpha.1_linux_arm64.tar.gz": "changed"}}.run(t)
	if err == nil || len(starting(calls, "skopeo ")) != 0 || len(starting(calls, "gh release create")) != 0 {
		t.Errorf("%v %q %s", err, calls, out)
	}
}
