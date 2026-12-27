package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFR_BACKUP_02_ARY107_AHubStartedWithRelativeFoldersBacksUp(t *testing.T) {
	clearKeyEnv(t)
	t.Chdir(t.TempDir())
	s := stopped{"etc", "data"}
	for _, dir := range []string{s.config, s.data} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	startChildHub(t, s.config, s.data).kill(t)
	if code, out, errb := s.run(t, adminPw, append(createAdminArgs("grace@example.test"), "--public-url", "https://hub.example.test")...); code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errb)
	}
	hub := startChildHub(t, s.config, s.data)
	status, as := hub.signIn(t, "grace@example.test", adminPw)
	if status != 200 {
		t.Fatal(status)
	}
	as.origin = "https://hub.example.test"
	if status, _, answer := hub.send(t, "POST", "/api/v1/backups", "", as); status != 202 {
		t.Fatal(status, answer)
	}
	var run map[string]any
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		_, _, answer := hub.send(t, "GET", "/api/v1/backups", "", as)
		if items, _ := answer["items"].([]any); len(items) == 1 {
			if run = items[0].(map[string]any); run["status"] != "running" {
				break
			}
		}
	}
	if run["status"] != "ok" || run["downloadable"] != true {
		t.Fatal(fmt.Sprint(run), hub.log.String())
	}
	if found, _ := filepath.Glob("data/backups/backup-*.tar.gz"); len(found) != 1 {
		t.Fatal(found)
	}
	hub.kill(t)
}
