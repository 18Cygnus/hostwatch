package secrets

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const childMode, childDir = "HW_SECRETS_CHILD", "HW_SECRETS_CHILD_DIR"

func TestMain(m *testing.M) {
	mode, dir := os.Getenv(childMode), os.Getenv(childDir)
	switch mode {
	case "":
		os.Exit(m.Run())
	case "create":
		bufio.NewReader(os.Stdin).ReadString('\n')
	case "full disk":
		limit := syscall.Rlimit{Cur: 16, Max: 16}
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
			panic(err)
		}
	case "loop":
		for i := 0; ; i++ {
			sub := filepath.Join(dir, fmt.Sprint(i))
			if _, err := Create(context.Background(), sub); err != nil {
				panic(err)
			}
			fmt.Println(i)
		}
	}
	k, err := Create(context.Background(), dir)
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(1)
	}
	fmt.Println(k.ID())
	os.Exit(0)
}

func child(mode, dir string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), childMode+"="+mode, childDir+"="+dir)
	cmd.Stderr = os.Stderr
	return cmd
}

func env(pairs ...string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		for i := 0; i+1 < len(pairs); i += 2 {
			if pairs[i] == name {
				return pairs[i+1], true
			}
		}
		return "", false
	}
}

func write(t *testing.T, path string, data []byte, mode os.FileMode) string {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

func mustLoad(t *testing.T, dir string, lookup func(string) (string, bool)) (Key, string) {
	t.Helper()
	k, source, err := Load(dir, lookup)
	if err != nil {
		t.Fatal(err)
	}
	return k, source
}

func TestFR_SETUP_01_F3_01_CreatedOnceWith32BytesAndMode0600(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	dir := filepath.Join(t.TempDir(), "etc")
	if _, _, err := Load(dir, env()); !errors.Is(err, ErrNoKey) {
		t.Fatalf("empty folder: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("Load created the folder")
	}
	k, err := Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "master.key")
	info, err := os.Stat(path)
	if err != nil || info.Mode() != 0o600 || info.Size() != 32 {
		t.Fatalf("%v %v", info, err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("folder %v %v", info.Mode(), err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != string(k.raw()[:]) {
		t.Fatalf("file does not hold the key: %v", err)
	}
	again, err := Create(context.Background(), dir)
	if err != nil || again.ID() != k.ID() {
		t.Fatalf("second create: %v", err)
	}
	loaded, source := mustLoad(t, dir, env())
	if loaded.ID() != k.ID() || source != path {
		t.Fatalf("second start: %s from %s", loaded.ID(), source)
	}
	if other, err := Create(context.Background(), t.TempDir()); err != nil || other.ID() == k.ID() {
		t.Fatalf("two hubs got the same key: %v", err)
	}
	if got := entries(t, dir); !slices.Equal(got, []string{"master.key"}) {
		t.Fatalf("folder holds %v", got)
	}
}

func TestFR_SETUP_01_F3_02_ProcessesCreatingAtOnceShareOneKey(t *testing.T) {
	for range 5 {
		dir := t.TempDir()
		var cmds []*exec.Cmd
		var outs []*strings.Builder
		var release []func()
		for range 8 {
			cmd := child("create", dir)
			out := &strings.Builder{}
			cmd.Stdout = out
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			cmds, outs, release = append(cmds, cmd), append(outs, out), append(release, func() { in.Close() })
		}
		for _, r := range release {
			r()
		}
		ids := map[string]bool{}
		for i, cmd := range cmds {
			if err := cmd.Wait(); err != nil {
				t.Fatalf("%v: %s", err, outs[i])
			}
			ids[strings.TrimSpace(outs[i].String())] = true
		}
		k, _ := mustLoad(t, dir, env())
		if len(ids) != 1 || !ids[k.ID()] {
			t.Fatalf("keys %v, file holds %s", ids, k.ID())
		}
	}
}

func TestFR_SETUP_01_F3_02_GoroutinesCreatingAtOnceShareOneKey(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	ids := make([]string, 32)
	for i := range ids {
		wg.Go(func() {
			k, err := Create(context.Background(), dir)
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = k.ID()
		})
	}
	wg.Wait()
	if len(slices.Compact(ids)) != 1 {
		t.Fatalf("keys %v", ids)
	}
}

func TestFR_SETUP_01_F3_02_KilledProcessNeverLeavesAPartialKey(t *testing.T) {
	for range 20 {
		dir := t.TempDir()
		cmd := child("loop", dir)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if !bufio.NewScanner(out).Scan() {
			t.Fatal("child created nothing")
		}
		time.Sleep(rand.N(20 * time.Millisecond))
		cmd.Process.Kill()
		cmd.Wait()
		for _, sub := range entries(t, dir) {
			info, err := os.Stat(filepath.Join(dir, sub, "master.key"))
			if err == nil && (info.Size() != 32 || info.Mode() != 0o600) {
				t.Fatalf("partial key: %d bytes, %v", info.Size(), info.Mode())
			}
			k, err := Create(context.Background(), filepath.Join(dir, sub))
			if err != nil {
				t.Fatalf("next start: %v", err)
			}
			if got := entries(t, filepath.Join(dir, sub)); !slices.Equal(got, []string{"master.key"}) || k.raw == nil {
				t.Fatalf("folder holds %v", got)
			}
		}
	}
}

func TestFR_SETUP_01_F3_02_StalePartialFileIsNotUsed(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "master.key.tmp"), []byte("half a key"), 0o644)
	if _, _, err := Load(dir, env()); !errors.Is(err, ErrNoKey) {
		t.Fatalf("partial file was read: %v", err)
	}
	k, err := Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded, _ := mustLoad(t, dir, env()); loaded.ID() != k.ID() {
		t.Fatal("different key")
	}
	if got := entries(t, dir); !slices.Equal(got, []string{"master.key"}) {
		t.Fatalf("folder holds %v", got)
	}
}

func TestFR_SETUP_01_F3_02_FullDiskGivesAnErrorAndNoFile(t *testing.T) {
	dir := t.TempDir()
	out, err := child("full disk", dir).Output()
	if err == nil || !strings.HasPrefix(string(out), "error:") || !strings.Contains(string(out), "file too large") {
		t.Fatalf("%v %s", err, out)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

func TestFR_SETUP_01_F3_02_UnwritableFolderIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if k, err := Create(context.Background(), dir); err == nil || k.raw != nil {
		t.Fatalf("created in a read-only folder: %v", err)
	}
}

func TestFR_SETUP_01_F3_03_SourcesAndPriority(t *testing.T) {
	disk, variable, mounted := testKey(1), testKey(2), testKey(3)
	for name, content := range map[string][]byte{"raw": nil, "recovery": []byte(disk.Recovery() + "\n")} {
		t.Run(name+" master.key", func(t *testing.T) {
			dir := t.TempDir()
			if content == nil {
				content = disk.raw()[:]
			}
			path := write(t, filepath.Join(dir, "master.key"), content, 0o600)
			k, source := mustLoad(t, dir, env())
			if k.ID() != disk.ID() || source != path {
				t.Fatalf("%s from %s", k.ID(), source)
			}
			k, source = mustLoad(t, dir, env("HOSTWATCH_MASTER_KEY", strings.ToLower(variable.Recovery())))
			if k.ID() != variable.ID() || source != "HOSTWATCH_MASTER_KEY" {
				t.Fatalf("env must win: %s from %s", k.ID(), source)
			}
			for _, form := range [][]byte{mounted.raw()[:], []byte(mounted.Recovery())} {
				secret := write(t, filepath.Join(t.TempDir(), "docker-secret"), form, 0o444)
				k, source = mustLoad(t, dir, env("HOSTWATCH_MASTER_KEY_FILE", secret))
				if k.ID() != mounted.ID() || source != secret {
					t.Fatalf("env file must win: %s from %s", k.ID(), source)
				}
			}
		})
	}
	t.Run("env creates no file", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "etc")
		mustLoad(t, dir, env("HOSTWATCH_MASTER_KEY", variable.Recovery()))
		if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("Load wrote something")
		}
	})
}

func typo(k Key) string {
	text := k.Recovery()
	for _, c := range "BCDEFGH" {
		if _, err := ParseRecovery(string(c) + text[1:]); err != nil {
			return string(c) + text[1:]
		}
	}
	panic("no typo is caught")
}

func TestFR_SETUP_01_F3_03_BadSourcesAreRefusedWithoutShowingThem(t *testing.T) {
	good := testKey(1)
	const junk = "hunter2-hunter2-hunter2-hunter2-hunter2"
	mistyped := typo(good)
	dir := t.TempDir()
	secret := write(t, filepath.Join(dir, "secret"), good.raw()[:], 0o600)
	junkFile := write(t, filepath.Join(dir, "junk"), []byte(junk), 0o600)
	for name, c := range map[string]struct {
		file   []byte
		lookup func(string) (string, bool)
		says   string
	}{
		"both env vars":           {lookup: env("HOSTWATCH_MASTER_KEY", good.Recovery(), "HOSTWATCH_MASTER_KEY_FILE", secret), says: "not both"},
		"env junk":                {file: good.raw()[:], lookup: env("HOSTWATCH_MASTER_KEY", junk), says: "HOSTWATCH_MASTER_KEY"},
		"env raw bytes":           {file: good.raw()[:], lookup: env("HOSTWATCH_MASTER_KEY", string(good.raw()[:])), says: "HOSTWATCH_MASTER_KEY"},
		"env mistyped":            {lookup: env("HOSTWATCH_MASTER_KEY", mistyped), says: "mistyped"},
		"env file missing":        {file: good.raw()[:], lookup: env("HOSTWATCH_MASTER_KEY_FILE", filepath.Join(dir, "absent")), says: "absent"},
		"env file junk":           {file: good.raw()[:], lookup: env("HOSTWATCH_MASTER_KEY_FILE", junkFile), says: junkFile},
		"env file is a folder":    {lookup: env("HOSTWATCH_MASTER_KEY_FILE", dir), says: dir},
		"file empty":              {file: []byte{}, says: "master.key"},
		"file cut to 31 bytes":    {file: good.raw()[:31], says: "master.key"},
		"file raw with newline":   {file: append(slices.Clone(good.raw()[:]), '\n'), says: "master.key"},
		"file junk":               {file: []byte(junk), says: "master.key"},
		"file mistyped recovery":  {file: []byte(mistyped), says: "mistyped"},
		"file truncated recovery": {file: []byte(good.Recovery()[:60]), says: "master.key"},
	} {
		t.Run(name, func(t *testing.T) {
			config := t.TempDir()
			path := filepath.Join(config, "master.key")
			if c.file != nil {
				write(t, path, c.file, 0o600)
			}
			lookup := c.lookup
			if lookup == nil {
				lookup = env()
			}
			k, _, err := Load(config, lookup)
			if err == nil || k.raw != nil || errors.Is(err, ErrNoKey) || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("error %v", err)
			}
			for _, shown := range []string{"hunter2", string(good.raw()[1:9]), good.Recovery()[5:19], mistyped[:14]} {
				if strings.Contains(err.Error(), shown) {
					t.Fatalf("error shows the content: %v", err)
				}
			}
			if c.file != nil && c.lookup == nil {
				if _, err := Create(context.Background(), config); err == nil {
					t.Fatal("Create accepted a damaged key")
				}
				if data, _ := os.ReadFile(path); string(data) != string(c.file) {
					t.Fatal("damaged key was overwritten")
				}
			}
		})
	}
}

func TestFR_SETUP_01_F3_02_DanglingSymlinkIsNotAMissingKey(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "unmounted", "key"), filepath.Join(dir, "master.key")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(dir, env()); err == nil || errors.Is(err, ErrNoKey) {
		t.Fatalf("Load: %v", err)
	}
	if _, err := Create(context.Background(), dir); err == nil {
		t.Fatal("Create replaced the link")
	}
	if info, err := os.Lstat(filepath.Join(dir, "master.key")); err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("link gone: %v", err)
	}
}

func TestNFR_17_F3_11_LooseModeOrForeignOwnerIsRefused(t *testing.T) {
	k := testKey(1)
	for _, mode := range []os.FileMode{0o644, 0o640, 0o604, 0o660, 0o606, 0o610, 0o601, 0o666, 0o777} {
		dir := t.TempDir()
		path := write(t, filepath.Join(dir, "master.key"), k.raw()[:], mode)
		for _, f := range []func() error{
			func() error { _, _, err := Load(dir, env()); return err },
			func() error { _, err := Create(context.Background(), dir); return err },
		} {
			err := f()
			if err == nil || errors.Is(err, ErrNoKey) || !strings.Contains(err.Error(), "chmod 600 "+path) {
				t.Fatalf("%o: %v", mode, err)
			}
		}
		if info, err := os.Stat(path); err != nil || info.Mode() != mode {
			t.Fatalf("mode changed: %v", info.Mode())
		}
	}
	for _, mode := range []os.FileMode{0o600, 0o400} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "master.key"), k.raw()[:], mode)
		mustLoad(t, dir, env())
	}
	t.Run("owned by another user", func(t *testing.T) {
		dir := t.TempDir()
		path := write(t, filepath.Join(dir, "master.key"), k.raw()[:], 0o600)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		me := os.Geteuid()
		if err := checkPrivate(path, info, me); err != nil {
			t.Fatal(err)
		}
		err = checkPrivate(path, info, me+1)
		for _, want := range []string{fmt.Sprintf("sudo -u '#%d'", me), fmt.Sprintf("chown %d %s", me+1, path)} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("error %v, want %q", err, want)
			}
		}
	})
}

func TestFR_SETUP_01_F3_10_KeyInsideTheBackupFolderIsRefused(t *testing.T) {
	root := t.TempDir()
	mkdir := func(parts ...string) string {
		dir := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	link := func(target, name string) string {
		path := filepath.Join(root, name)
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	backups, etc := mkdir("data", "backups"), mkdir("etc")
	nested := mkdir("data", "backups", "nested")
	key := write(t, filepath.Join(backups, "key"), testKey(1).raw()[:], 0o600)
	outside := write(t, filepath.Join(etc, "key"), testKey(1).raw()[:], 0o600)
	linkedDir := link(backups, "linked-backups")
	configLink := link(nested, "linked-config")
	fileLink := mkdir("file-link")
	if err := os.Symlink(key, filepath.Join(fileLink, "master.key")); err != nil {
		t.Fatal(err)
	}
	linkOut := mkdir("data", "backups", "link-out")
	if err := os.Symlink(outside, filepath.Join(linkOut, "master.key")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	for name, c := range map[string]struct {
		backup, config, keyFile string
	}{
		"config is the backup folder":   {backup: backups, config: backups},
		"config below it":               {backup: backups, config: nested},
		"config not yet created":        {backup: backups, config: filepath.Join(backups, "new", "etc")},
		"new folder below a link":       {backup: backups, config: filepath.Join(configLink, "new")},
		"backup folder is a link":       {backup: linkedDir, config: nested},
		"config is a link into it":      {backup: backups, config: configLink},
		"master.key links into it":      {backup: backups, config: fileLink},
		"link inside pointing outside":  {backup: backups, config: linkOut},
		"relative config":               {backup: backups, config: "data/backups"},
		"relative config with dots":     {backup: backups, config: "etc/../data/backups/nested"},
		"env file inside":               {backup: backups, config: etc, keyFile: key},
		"relative env file":             {backup: backups, config: etc, keyFile: "data/backups/key"},
		"env file through a link":       {backup: backups, config: etc, keyFile: filepath.Join(linkedDir, "key")},
		"master.key inside, env unused": {backup: backups, config: backups, keyFile: outside},
		"neither folder exists yet":     {backup: filepath.Join(root, "new", "backups"), config: filepath.Join(root, "new", "backups", "etc")},
		"not yet there, behind a link":  {backup: filepath.Join(linkedDir, "later"), config: filepath.Join(backups, "later")},
	} {
		t.Run(name, func(t *testing.T) {
			err := CheckOutside(c.backup, c.config, env("HOSTWATCH_MASTER_KEY_FILE", c.keyFile))
			if err == nil || !strings.Contains(err.Error(), " is inside "+c.backup) {
				t.Fatalf("error %v", err)
			}
		})
	}
	for name, c := range map[string]struct{ backup, config, keyFile string }{
		"separate folders":            {backup: backups, config: etc},
		"separate env file":           {backup: backups, config: etc, keyFile: outside},
		"backup folder not yet there": {backup: filepath.Join(root, "data", "later"), config: etc},
		"backup inside config":        {backup: mkdir("etc", "backups"), config: etc},
		"name is only a prefix":       {backup: backups, config: mkdir("data", "backups-etc")},
	} {
		t.Run(name, func(t *testing.T) {
			if err := CheckOutside(c.backup, c.config, env("HOSTWATCH_MASTER_KEY_FILE", c.keyFile)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func keyTextInAVariable(k Key) map[string]string {
	text := k.Recovery()
	return map[string]string{
		"the recovery key":       text,
		"one wrong character":    "7" + text[1:],
		"cut off":                text[:37],
		"lower case, no hyphens": strings.ToLower(strings.ReplaceAll(text, "-", "")),
		"relative path":          "secrets/master",
	}
}

func TestNFR_14_F3_03_AKeyPutInTheFileVariableIsNeverPrinted(t *testing.T) {
	k := testKey(5)
	for name, value := range keyTextInAVariable(k) {
		t.Run(name, func(t *testing.T) {
			got, _, err := Load(t.TempDir(), env("HOSTWATCH_MASTER_KEY_FILE", value))
			if err == nil || got.raw != nil || errors.Is(err, ErrNoKey) || !strings.Contains(err.Error(), "HOSTWATCH_MASTER_KEY_FILE must be an absolute path") {
				t.Fatalf("error %v", err)
			}
			for i := 0; i+4 <= len(value); i++ {
				if strings.Contains(err.Error(), value[i:i+4]) && value != "secrets/master" {
					t.Fatalf("error shows %q: %v", value[i:i+4], err)
				}
			}
			if strings.Contains(err.Error(), value) {
				t.Fatalf("error shows the value: %v", err)
			}
		})
	}
}

func TestFR_SETUP_01_F3_02_AKeyPutBackWhileCreatingIsNotOverwritten(t *testing.T) {
	if runtime.NumCPU() < 2 {
		t.Skip("the race needs two CPUs")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(max(2, runtime.GOMAXPROCS(0))))
	restored := testKey(7)
	during := 0
	for attempt := 0; attempt < 5000 && during < 20; attempt++ {
		dir := t.TempDir()
		path := filepath.Join(dir, "master.key")
		saved := write(t, filepath.Join(t.TempDir(), "master.key.old"), restored.raw()[:], 0o600)
		finished, moved := make(chan struct{}), make(chan bool)
		go func() {
			seen := false
			for !seen {
				select {
				case <-finished:
					moved <- false
					return
				default:
					_, err := os.Lstat(path + ".tmp")
					seen = err == nil
				}
			}
			moved <- os.Rename(saved, path) == nil
		}()
		Create(context.Background(), dir)
		close(finished)
		if !<-moved {
			continue
		}
		during++
		data, err := os.ReadFile(path)
		if err != nil || string(data) != string(restored.raw()[:]) {
			t.Fatalf("the restored key was overwritten: %v", err)
		}
		if k, err := Create(context.Background(), dir); err != nil || k.ID() != restored.ID() {
			t.Fatalf("next start: %v", err)
		}
	}
	if during == 0 {
		t.Fatal("the key was never put back while creating")
	}
	t.Logf("put back during %d creations", during)
}

func TestFR_SETUP_01_F3_02_SecondLinkLeftByAKilledProcessIsRemoved(t *testing.T) {
	dir := t.TempDir()
	k, err := Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "master.key")
	if err := os.Link(path, path+".tmp"); err != nil {
		t.Fatal(err)
	}
	if again, err := Create(context.Background(), dir); err != nil || again.ID() != k.ID() {
		t.Fatalf("%v", err)
	}
	if got := entries(t, dir); !slices.Equal(got, []string{"master.key"}) {
		t.Fatalf("folder holds %v", got)
	}
}

func TestFR_SETUP_01_F3_03_AKeyVariableThatIsSetButEmptyIsRefused(t *testing.T) {
	good := testKey(1)
	secret := write(t, filepath.Join(t.TempDir(), "secret"), good.raw()[:], 0o600)
	for name, c := range map[string]struct {
		lookup func(string) (string, bool)
		says   string
	}{
		"key":                  {env("HOSTWATCH_MASTER_KEY", ""), "HOSTWATCH_MASTER_KEY is set but empty"},
		"file":                 {env("HOSTWATCH_MASTER_KEY_FILE", ""), "HOSTWATCH_MASTER_KEY_FILE is set but empty"},
		"empty file, good key": {env("HOSTWATCH_MASTER_KEY", good.Recovery(), "HOSTWATCH_MASTER_KEY_FILE", ""), "HOSTWATCH_MASTER_KEY_FILE is set but empty"},
		"empty key, good file": {env("HOSTWATCH_MASTER_KEY", "", "HOSTWATCH_MASTER_KEY_FILE", secret), "HOSTWATCH_MASTER_KEY is set but empty"},
	} {
		for _, onDisk := range []bool{false, true} {
			dir := t.TempDir()
			if onDisk {
				write(t, filepath.Join(dir, "master.key"), good.raw()[:], 0o600)
			}
			k, _, err := Load(dir, c.lookup)
			if err == nil || k.raw != nil || errors.Is(err, ErrNoKey) || !strings.Contains(err.Error(), c.says+": give it a value or unset it") {
				t.Fatalf("%s, file on disk %v: %v", name, onDisk, err)
			}
		}
	}
}

func TestFR_SETUP_01_F3_03_ThirtyTwoBytesOfTextAreNotARawKey(t *testing.T) {
	text := testKey(1).Recovery()
	for name, content := range map[string]string{
		"recovery key cut to 32":             text[:32],
		"recovery key cut to 31 and newline": text[:31] + "\n",
		"recovery key cut to 30 and CRLF":    text[:30] + "\r\n",
		"openssl rand -hex 16":               "9f86d081884c7d659a2feaa0c55ad015",
		"a passphrase":                       "correct horse battery staple !!!",
	} {
		t.Run(name, func(t *testing.T) {
			if len(content) != 32 {
				t.Fatalf("fixture is %d bytes", len(content))
			}
			dir := t.TempDir()
			write(t, filepath.Join(dir, "master.key"), []byte(content), 0o600)
			mounted := write(t, filepath.Join(t.TempDir(), "secret"), []byte(content), 0o600)
			for _, lookup := range []func(string) (string, bool){env(), env("HOSTWATCH_MASTER_KEY_FILE", mounted)} {
				k, _, err := Load(dir, lookup)
				if err == nil || k.raw != nil || !strings.Contains(err.Error(), "want 32 raw bytes or a recovery key") {
					t.Fatalf("error %v", err)
				}
			}
		})
	}
	t.Run("one byte that is not text", func(t *testing.T) {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "master.key"), []byte(strings.Repeat("a", 31)+"\x00"), 0o600)
		mustLoad(t, dir, env())
	})
}
