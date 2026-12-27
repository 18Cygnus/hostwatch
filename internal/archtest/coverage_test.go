package archtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCI_FRCoverageListsOnlyWhatNoTestNames(t *testing.T) {
	script, err := filepath.Abs("../../scripts/fr-coverage")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	prd := ""
	for _, id := range []string{"A-01", "A-02", "B-03", "B-04", "C-05", "C-06", "D-01", "D-07", "D-08", "D-09", "D-10"} {
		prd += "**FR-" + id + " title.** text\n"
	}
	for path, body := range map[string]string{
		"spec/01-prd.md": prd,
		"x/a_test.go": "package x\n\nfunc TestFR_A_01_X(t *testing.T) {}\nfunc TestAC_SEC_02_FR_A_02_X(t *testing.T) {}\n\n" +
			"func helper() { _ = \"FR_D_07\" }\n",
		"x/b_test.go":                       "package x\n\nfunc TestFR_D_100(t *testing.T) {}\n",
		"web/tools/test/a.test.mjs":         "test('FR_B_03 it', () => {});\ntest(`AC_SEC_05 FR_B_04 ${x}`, () => {});\n// FR_D_08\n",
		"web/tools/e2e/a.spec.ts":           "test('FR_C_05 it', async () => {});\n  await t.test(\"the FR_C_06\", () => {});\n",
		"web/tools/node_modules/a.test.mjs": "test('FR_D_09 it', () => {});\n",
		"web/tools/test/harness.mjs":        "test('FR_D_10 it', () => {});\n",
	} {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	cmd := exec.Command(script, "--spec-dir", filepath.Join(dir, "spec"))
	cmd.Dir = dir
	out, err := cmd.Output()
	want := "FR-D-01 FR-D-07 FR-D-08 FR-D-09 FR-D-10"
	if got := strings.Join(strings.Fields(string(out)), " "); err == nil || got != want {
		t.Fatalf("listed %q with %v, want %q", got, err, want)
	}
}
