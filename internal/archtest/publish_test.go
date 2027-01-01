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
	bundle  []string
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
		"bundle.json":                      "the signature\n",
		"dist/release/checksums.txt": fmt.Sprintf("%x  %s\n%x  %s\n",
			sha256.Sum256([]byte("amd64")), archive("amd64"), sha256.Sum256([]byte("arm64")), archive("arm64")),
	}
	stubs := map[string]string{"skopeo": "", "gh": `case $2 in create) while [ "$1" != --notes-file ]; do shift; done; cat "$2" dist/release/*.sigstore.json >>"$CALLS.notes" ;; esac`}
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
	bundle := p.bundle
	if bundle == nil {
		bundle = []string{"bundle.json"}
	}
	cmd := exec.Command(script, append([]string{p.version}, bundle...)...)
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
		" dist/release/hostwatch_0.1.0-alpha.1_linux_amd64.tar.gz", " dist/release/hostwatch_0.1.0-alpha.1_linux_arm64.tar.gz",
		" dist/release/hostwatch_0.1.0-alpha.1.sigstore.json"} {
		if !strings.Contains(create[0]+" ", arg) {
			t.Errorf("gh release create lacks %q: %s", arg, create[0])
		}
	}
	if !strings.Contains(out, "The notes.") || !strings.Contains(out, "the signature") || strings.Contains(out, "Older.") {
		t.Errorf("release notes: %q", out)
	}
	calls, out, err = publishing{version: "0.1.0-rc.1"}.run(t)
	if err != nil || len(starting(calls, "gh release create v0.1.0-rc.1 --verify-tag --title v0.1.0-rc.1 ")) != 1 || !strings.Contains(strings.Join(calls, "\n"), " --prerelease ") {
		t.Errorf("a release candidate is a prerelease: %v %q %s", err, calls, out)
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
		if !strings.HasPrefix(use, "actions/checkout@") && !strings.HasPrefix(use, "actions/download-artifact@") && !strings.HasPrefix(use, "actions/attest@") {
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
	listing := func(body string) map[string]string {
		return map[string]string{"gh": `[ "$2" != list ] || { ` + body + `; }`}
	}
	refused := func(name, why string, stubs map[string]string) {
		t.Helper()
		calls, out, err := publishing{version: "0.1.0-alpha.1", stubs: stubs}.run(t)
		if err == nil || !strings.Contains(out, why) || len(starting(calls, "skopeo ")) != 0 || len(starting(calls, "gh release create")) != 0 {
			t.Errorf("%s: %v %q %s", name, err, calls, out)
		}
	}
	refused("published", "already published", listing(`echo v0.1.0-alpha.2; echo v0.1.0-alpha.1`))
	refused("GitHub answers 502", "cannot ask GitHub", listing(`echo "HTTP 502: Bad Gateway" >&2; exit 1`))
	refused("GitHub fails after a partial answer", "cannot ask GitHub", listing(`echo v0.0.9; exit 1`))
	calls, out, err := publishing{version: "0.1.0-alpha.1", stubs: listing(`echo v0.1.0-alpha.10; echo v0.1.0-alpha.1-rc; echo xv0.1.0-alpha.1`)}.run(t)
	if err != nil || len(starting(calls, "skopeo copy")) != 2 || len(starting(calls, "gh release create")) != 1 {
		t.Errorf("another version blocks the release: %v %q %s", err, calls, out)
	}
	want := []string{"gh release list --limit 1000 --json tagName,isDraft -q .[] | select(.isDraft | not) | .tagName"}
	if asked := starting(calls, "gh release list"); !slices.Equal(asked, want) {
		t.Errorf("asked %q, a draft that was left behind must not count", asked)
	}
}

func TestNFR_12_R0_04_AnArchiveThatDoesNotMatchItsChecksumIsNotPublished(t *testing.T) {
	calls, out, err := publishing{version: "0.1.0-alpha.1", changes: map[string]string{"dist/release/hostwatch_0.1.0-alpha.1_linux_arm64.tar.gz": "changed"}}.run(t)
	if err == nil || len(starting(calls, "skopeo ")) != 0 || len(starting(calls, "gh release create")) != 0 {
		t.Errorf("%v %q %s", err, calls, out)
	}
}

func TestNFR_12_ARY146_AReleaseWithoutItsSignatureIsNotPublished(t *testing.T) {
	for _, bundle := range [][]string{{}, {"no-such-file"}} {
		calls, out, err := publishing{version: "0.1.0-alpha.1", bundle: bundle}.run(t)
		if err == nil || len(starting(calls, "skopeo ")) != 0 || len(starting(calls, "gh release create")) != 0 {
			t.Errorf("%q: %v %q %s", bundle, err, calls, out)
		}
	}
	calls, out, err := publishing{version: "0.1.0-alpha.1", stubs: map[string]string{"gh": `[ "$1" != attestation ]`}}.run(t)
	want := []string{"gh attestation verify dist/release/checksums.txt --bundle dist/release/hostwatch_0.1.0-alpha.1.sigstore.json --repo 18Cygnus/hostwatch" +
		" --cert-identity https://github.com/18Cygnus/hostwatch/.github/workflows/release.yml@refs/tags/v0.1.0-alpha.1"}
	if err == nil || !slices.Equal(starting(calls, "gh attestation"), want) || len(starting(calls, "skopeo ")) != 0 || len(starting(calls, "gh release create")) != 0 {
		t.Errorf("a signature that does not verify: %v %q %s", err, calls, out)
	}
}

func TestNFR_12_ARY146_TheSignatureCoversTheArchivesTheChecksumsAndBothImageDigests(t *testing.T) {
	script, err := filepath.Abs("../../scripts/release-subjects")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	image := func(name, index string) {
		t.Helper()
		write("index.json", index)
		if out, err := exec.Command("tar", "-C", dir, "-cf", filepath.Join(dir, "dist", name+".tar"), "index.json").CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	var want strings.Builder
	for _, name := range []string{"checksums.txt", "hostwatch_1.2.3_linux_amd64.tar.gz", "hostwatch_1.2.3_linux_arm64.tar.gz"} {
		write("dist/release/"+name, name)
		fmt.Fprintf(&want, "%x  %s\n", sha256.Sum256([]byte(name)), name)
	}
	digests := map[string]string{"hostwatch": strings.Repeat("a", 64), "hostwatch-agent": strings.Repeat("b", 64)}
	for _, name := range []string{"hostwatch", "hostwatch-agent"} {
		image(name, `{"manifests":[{"digest":"sha256:`+digests[name]+`"}]}`)
		fmt.Fprintf(&want, "%s  ghcr.io/18cygnus/%s\n", digests[name], name)
	}
	subjects := func() (string, error) {
		cmd := exec.Command(script)
		cmd.Dir = dir
		out, err := cmd.Output()
		return string(out), err
	}
	if out, err := subjects(); err != nil || out != want.String() {
		t.Errorf("%v\n%s\nwant\n%s", err, out, want.String())
	}
	for _, broken := range []string{"", "{}", `{"manifests":[]}`, `{"manifests":[{"digest":"latest"}]}`} {
		image("hostwatch-agent", broken)
		if out, err := subjects(); err == nil {
			t.Errorf("an image index %q gives\n%s", broken, out)
		}
	}
	image("hostwatch-agent", `{"manifests":[{"digest":"sha256:`+digests["hostwatch-agent"]+`"}]}`)
	if err := os.Remove(filepath.Join(dir, "dist/release/checksums.txt")); err != nil {
		t.Fatal(err)
	}
	if out, err := subjects(); err == nil {
		t.Errorf("without checksums.txt it gives\n%s", out)
	}
}

func TestNFR_12_ARY146_OnlyTheApprovedPublishJobSignsBeforeItPublishes(t *testing.T) {
	jobs := workflowJobs(t, "release.yml")
	publish := jobs["publish"]
	for _, want := range []string{
		"environment: release\n", "id-token: write\n", "attestations: write\n",
		"subject-checksums: ${{ runner.temp }}/subjects\n",
		"BUNDLE: ${{ steps.attest.outputs.bundle-path }}\n",
	} {
		if !strings.Contains(publish, want) {
			t.Errorf("publish lacks %q", want)
		}
	}
	at := -1
	for _, step := range []string{"scripts/release-subjects >", "uses: actions/attest@", `scripts/release-publish "$VERSION" "$BUNDLE"`} {
		next := strings.Index(publish, step)
		if next <= at {
			t.Errorf("publish does not run %q in this order", step)
		}
		at = next
	}
	if !strings.Contains(jobs["build"], "scripts/release-subjects >") {
		t.Error("a pull request does not try the list of what is signed")
	}
}
