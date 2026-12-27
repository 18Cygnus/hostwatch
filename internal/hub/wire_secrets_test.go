package hub

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	channelA = "chn_01AAAAAAAAAAAAAAAAAAAAAAAA"
	channelB = "chn_01BBBBBBBBBBBBBBBBBBBBBBBB"
)

type hubDirs struct {
	t         *testing.T
	config    string
	data      string
	keyFile   string
	env       map[string]string
	db        *sqlitex.DB
	logs      *bytes.Buffer
	lastError []string
}

func newHub(t *testing.T) *hubDirs {
	t.Helper()
	root := t.TempDir()
	h := &hubDirs{t: t, config: filepath.Join(root, "etc"), data: filepath.Join(root, "data"), env: map[string]string{}, logs: &bytes.Buffer{}}
	h.keyFile = filepath.Join(h.config, "master.key")
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: h.data})
	if err != nil {
		t.Fatal(err)
	}
	h.db = db
	t.Cleanup(func() { db.Close() })
	return h
}

func (h *hubDirs) start() (secrets.Key, error) {
	k, err := StartSecrets(h.t.Context(), h.db, h.config, h.data, func(name string) (string, bool) {
		value, set := h.env[name]
		return value, set
	})
	if err != nil {
		h.lastError = append(h.lastError, err.Error())
	}
	return k, err
}

func (h *hubDirs) mustStart() secrets.Key {
	h.t.Helper()
	k, err := h.start()
	if err != nil {
		h.t.Fatal(err)
	}
	return k
}

func (h *hubDirs) write(statement string, args ...any) {
	h.t.Helper()
	if err := h.db.Hostwatch.Writer.Do(h.t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(statement, args...)
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *hubDirs) query(query string, args ...any) []byte {
	h.t.Helper()
	var out []byte
	if err := h.db.Hostwatch.Reader.Do(h.t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow(query, args...).Scan(&out)
	}); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *hubDirs) flags() string {
	return string(h.query(`SELECT (SELECT group_concat(needs_reentry, '') FROM (SELECT needs_reentry FROM notification_channels ORDER BY id))
		|| ' ' || (SELECT s3_needs_reentry FROM backup_settings) || (SELECT heartbeat_needs_reentry FROM hub_settings)`))
}

func (h *hubDirs) meta() string {
	return string(h.query("SELECT key_state || ' ' || coalesce(master_key_id, '-') || ' ' || known_key_ids FROM secret_meta"))
}

func (h *hubDirs) want(state string, current secrets.Key, known ...secrets.Key) {
	h.t.Helper()
	ids := []string{}
	for _, k := range known {
		ids = append(ids, `"`+k.ID()+`"`)
	}
	want := state + " " + current.ID() + " [" + strings.Join(ids, ",") + "]"
	if got := h.meta(); got != want {
		h.t.Fatalf("secret_meta %q, want %q", got, want)
	}
}

func (h *hubDirs) ciphertexts() []byte {
	return h.query(`SELECT (SELECT group_concat(hex(config_enc) || key_id) FROM (SELECT * FROM notification_channels ORDER BY id))
		|| (SELECT hex(s3_secret_enc) || s3_key_id FROM backup_settings) || (SELECT hex(heartbeat_url_enc) || heartbeat_key_id FROM hub_settings)`)
}

var plaintexts = []string{`{"token":"TESTTOKEN-A"}`, `{"token":"TESTTOKEN-B"}`, "TESTS3SECRET", "https://hc.example.test/TESTTEST"}

func (h *hubDirs) storeSecrets(k secrets.Key) {
	h.t.Helper()
	for i, id := range []string{channelA, channelB} {
		h.write("INSERT INTO notification_channels (id, name, type, config_enc, key_id) VALUES (?, ?, 'ntfy', ?, ?)",
			id, id, k.Seal(secrets.ChannelConfig(id), []byte(plaintexts[i])), k.ID())
	}
	h.write("UPDATE backup_settings SET s3_secret_enc = ?, s3_key_id = ?", k.Seal(secrets.S3Secret(), []byte(plaintexts[2])), k.ID())
	h.write("UPDATE hub_settings SET heartbeat_url_enc = ?, heartbeat_key_id = ?", k.Seal(secrets.HeartbeatURL(), []byte(plaintexts[3])), k.ID())
}

func (h *hubDirs) refillChannelA(k secrets.Key) {
	h.write("UPDATE notification_channels SET config_enc = ?, key_id = ?, needs_reentry = 0 WHERE id = ?",
		k.Seal(secrets.ChannelConfig(channelA), []byte(plaintexts[0])), k.ID(), channelA)
}

func (h *hubDirs) open(k secrets.Key, f secrets.Field, query string) (string, error) {
	plain, err := k.Open(f, h.query(query))
	return string(plain), err
}

func (h *hubDirs) move(from, to string) {
	h.t.Helper()
	if err := os.Rename(from, to); err != nil {
		h.t.Fatal(err)
	}
}

func TestFR_SETUP_01_F3_01_FirstStartCreatesTheKeyOnce(t *testing.T) {
	h := newHub(t)
	k := h.mustStart()
	info, err := os.Stat(h.keyFile)
	if err != nil || info.Mode() != 0o600 || info.Size() != 32 {
		t.Fatalf("%v %v", info, err)
	}
	h.want("ok", k, k)
	if checked := h.query("SELECT coalesce(last_checked_at, 0) >= created_at FROM secret_meta"); string(checked) != "1" {
		t.Fatal("last_checked_at not written")
	}
	before, err := os.ReadFile(h.keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if again := h.mustStart(); again.ID() != k.ID() {
		t.Fatal("second start used another key")
	}
	after, err := os.ReadFile(h.keyFile)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("key file changed: %v", err)
	}
	h.want("ok", k, k)
}

func TestFR_SETUP_01_F3_03_EnvKeyCreatesNoFile(t *testing.T) {
	h := newHub(t)
	k, err := secrets.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.env["HOSTWATCH_MASTER_KEY"] = k.Recovery()
	if got := h.mustStart(); got.ID() != k.ID() {
		t.Fatal("env key not used")
	}
	if _, err := os.Stat(h.config); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("something was written in the config folder: %v", err)
	}
	h.want("ok", k, k)
}

func TestAC_SEC_16_F3_06_CiphertextCopiedBetweenRowsDoesNotOpen(t *testing.T) {
	h := newHub(t)
	k := h.mustStart()
	h.storeSecrets(k)
	a := "SELECT config_enc FROM notification_channels WHERE id = '" + channelA + "'"
	b := "SELECT config_enc FROM notification_channels WHERE id = '" + channelB + "'"
	if got, err := h.open(k, secrets.ChannelConfig(channelA), a); err != nil || got != plaintexts[0] {
		t.Fatalf("%q %v", got, err)
	}
	h.write("UPDATE notification_channels SET config_enc = (SELECT config_enc FROM notification_channels WHERE id = ?) WHERE id = ?", channelA, channelB)
	if got, err := h.open(k, secrets.ChannelConfig(channelB), b); err == nil || got != "" {
		t.Fatalf("channel B opened the config of channel A: %q", got)
	}
}

func TestFR_HUB_04_AC_SEC_16_F3_08_LostKeyKeepsCiphertextAndRecovers(t *testing.T) {
	h := newHub(t)
	old := h.mustStart()
	h.storeSecrets(old)
	stored := h.ciphertexts()
	h.move(h.keyFile, h.keyFile+".old")

	fresh := h.mustStart()
	if fresh.ID() == old.ID() {
		t.Fatal("no new key")
	}
	h.want("missing", fresh, old, fresh)
	if got := h.flags(); got != "11 11" {
		t.Fatalf("flags %q", got)
	}
	if !bytes.Equal(stored, h.ciphertexts()) {
		t.Fatal("old ciphertext changed")
	}
	h.mustStart()
	h.want("missing", fresh, old, fresh)

	h.refillChannelA(fresh)
	h.mustStart()
	h.want("missing", fresh, old, fresh)
	if got := h.flags(); got != "01 11" {
		t.Fatalf("flags %q", got)
	}

	h.move(h.keyFile, h.keyFile+".fresh")
	h.move(h.keyFile+".old", h.keyFile)
	if got := h.mustStart(); got.ID() != old.ID() {
		t.Fatal("old key not used")
	}
	h.want("mismatch", old, old, fresh)
	if got := h.flags(); got != "10 00" {
		t.Fatalf("flags %q", got)
	}
	got, err := h.open(old, secrets.S3Secret(), "SELECT s3_secret_enc FROM backup_settings")
	if err != nil || got != plaintexts[2] {
		t.Fatalf("%q %v", got, err)
	}
	h.refillChannelA(old)
	h.mustStart()
	h.want("ok", old, old, fresh)
	if got := h.flags(); got != "00 00" {
		t.Fatalf("flags %q", got)
	}
}

func TestFR_HUB_04_F3_08_DifferentKeyIsAMismatch(t *testing.T) {
	h := newHub(t)
	mine := h.mustStart()
	h.storeSecrets(mine)
	other, err := secrets.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.env["HOSTWATCH_MASTER_KEY"] = other.Recovery()
	for range 2 {
		h.mustStart()
		h.want("mismatch", other, mine, other)
		if got := h.flags(); got != "11 11" {
			t.Fatalf("flags %q", got)
		}
	}
	if !strings.Contains(h.logs.String(), "key_state=mismatch") {
		t.Fatalf("no warning in %s", h.logs)
	}
	delete(h.env, "HOSTWATCH_MASTER_KEY")
	h.mustStart()
	h.want("ok", mine, mine, other)
	if got := h.flags(); got != "00 00" {
		t.Fatalf("flags %q", got)
	}
}

func TestFR_HUB_04_F3_08_NothingEncryptedMeansNothingToReenter(t *testing.T) {
	h := newHub(t)
	first := h.mustStart()
	h.move(h.keyFile, h.keyFile+".old")
	second := h.mustStart()
	h.want("ok", second, first, second)
	if got := string(h.query("SELECT (SELECT s3_needs_reentry FROM backup_settings) || (SELECT heartbeat_needs_reentry FROM hub_settings)")); got != "00" {
		t.Fatalf("flags %q", got)
	}
}

func TestFR_HUB_04_F3_08_ChannelWithoutConfigStaysFlagged(t *testing.T) {
	h := newHub(t)
	k := h.mustStart()
	h.write("INSERT INTO notification_channels (id, name, type, needs_reentry) VALUES (?, 'x', 'ntfy', 1)", channelA)
	h.mustStart()
	h.want("ok", k, k)
	if got := h.flags(); got != "1 00" {
		t.Fatalf("flags %q", got)
	}
}

func TestFR_HUB_04_F3_09_InterruptedScanRepeatsToTheSameResult(t *testing.T) {
	lost := func(t *testing.T) (*hubDirs, secrets.Key) {
		h := newHub(t)
		old := h.mustStart()
		h.storeSecrets(old)
		h.move(h.keyFile, h.keyFile+".old")
		return h, old
	}
	check := func(t *testing.T, h *hubDirs, old secrets.Key) {
		t.Helper()
		k := h.mustStart()
		h.want("missing", k, old, k)
		if got := h.flags(); got != "11 11" {
			t.Fatalf("flags %q", got)
		}
	}
	interrupted := errors.New("killed")

	t.Run("after marking, before the key exists", func(t *testing.T) {
		h, old := lost(t)
		if err := h.db.Hostwatch.Writer.Do(t.Context(), config.MarkKeyMissing); err != nil {
			t.Fatal(err)
		}
		check(t, h, old)
	})
	t.Run("after the key exists, before the scan", func(t *testing.T) {
		h, old := lost(t)
		if err := h.db.Hostwatch.Writer.Do(t.Context(), config.MarkKeyMissing); err != nil {
			t.Fatal(err)
		}
		if _, err := secrets.Create(context.Background(), h.config); err != nil {
			t.Fatal(err)
		}
		check(t, h, old)
	})
	t.Run("inside the scan", func(t *testing.T) {
		h, old := lost(t)
		if err := h.db.Hostwatch.Writer.Do(t.Context(), config.MarkKeyMissing); err != nil {
			t.Fatal(err)
		}
		k, err := secrets.Create(context.Background(), h.config)
		if err != nil {
			t.Fatal(err)
		}
		before := h.meta() + h.flags()
		err = h.db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			if _, _, err := config.ScanSecrets(tx, k.ID()); err != nil {
				return err
			}
			return interrupted
		})
		if !errors.Is(err, interrupted) || h.meta()+h.flags() != before {
			t.Fatalf("scan was not atomic: %v", err)
		}
		check(t, h, old)
	})
	t.Run("cancelled start", func(t *testing.T) {
		h, old := lost(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := StartSecrets(ctx, h.db, h.config, h.data, func(string) (string, bool) { return "", false }); !errors.Is(err, context.Canceled) {
			t.Fatalf("%v", err)
		}
		check(t, h, old)
	})
}

func TestFR_SETUP_01_F3_10_StartRefusesAKeyInTheBackupFolder(t *testing.T) {
	for name, c := range map[string]struct {
		localDir string
		config   func(h *hubDirs) string
	}{
		"default relative folder": {"", func(h *hubDirs) string { return filepath.Join(h.data, "backups") }},
		"below the default":       {"", func(h *hubDirs) string { return filepath.Join(h.data, "backups", "etc") }},
		"other relative folder":   {"../etc", func(h *hubDirs) string { return h.config }},
		"absolute folder":         {"ABSOLUTE", func(h *hubDirs) string { return h.config }},
		"through a symlink": {"", func(h *hubDirs) string {
			target := filepath.Join(h.data, "backups", "etc")
			if err := os.MkdirAll(target, 0o700); err != nil {
				h.t.Fatal(err)
			}
			if err := os.Symlink(target, h.config); err != nil {
				h.t.Fatal(err)
			}
			return h.config
		}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHub(t)
			switch c.localDir {
			case "":
			case "ABSOLUTE":
				h.write("UPDATE backup_settings SET local_dir = ?", filepath.Dir(h.config))
			default:
				h.write("UPDATE backup_settings SET local_dir = ?", c.localDir)
			}
			h.config = c.config(h)
			before := h.meta()
			if _, err := h.start(); err == nil || !strings.Contains(err.Error(), "is inside ") {
				t.Fatalf("error %v", err)
			}
			if _, err := os.Stat(filepath.Join(h.config, "master.key")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("a key was created in the backup folder: %v", err)
			}
			if h.meta() != before {
				t.Fatal("database changed")
			}
		})
	}
}

func TestFR_SETUP_01_F3_02_DamagedOrLooseKeyStopsTheStartAndTouchesNothing(t *testing.T) {
	for name, damage := range map[string]func(path string) error{
		"truncated": func(path string) error { return os.Truncate(path, 16) },
		"empty":     func(path string) error { return os.Truncate(path, 0) },
		"mode 0644": func(path string) error { return os.Chmod(path, 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHub(t)
			h.storeSecrets(h.mustStart())
			if err := damage(h.keyFile); err != nil {
				t.Fatal(err)
			}
			file, err := os.ReadFile(h.keyFile)
			if err != nil {
				t.Fatal(err)
			}
			before := h.meta() + h.flags()
			if _, err := h.start(); err == nil {
				t.Fatal("started")
			}
			after, err := os.ReadFile(h.keyFile)
			if err != nil || !bytes.Equal(file, after) || h.meta()+h.flags() != before {
				t.Fatalf("something changed: %v", err)
			}
		})
	}
}

func forms(raw []byte) [][]byte {
	recovery := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)[:48]
	out := [][]byte{raw}
	for _, s := range []string{
		hex.EncodeToString(raw), strings.ToUpper(hex.EncodeToString(raw)),
		recovery, strings.ToLower(recovery),
		base64.RawStdEncoding.EncodeToString(raw)[:42], base64.RawURLEncoding.EncodeToString(raw)[:42],
		recovery[:4] + "-" + recovery[4:8] + "-" + recovery[8:12] + "-" + recovery[12:16],
	} {
		out = append(out, []byte(s))
	}
	return out
}

func TestNFR_14_F3_12_KeyBytesAreNotInTheDatabasesLogsOrErrors(t *testing.T) {
	h := newHub(t)
	var keys [][]byte
	remember := func() secrets.Key {
		k := h.mustStart()
		raw, err := os.ReadFile(h.keyFile)
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, raw)
		return k
	}
	h.storeSecrets(remember())
	h.move(h.keyFile, h.keyFile+".old")
	remember()
	h.env["HOSTWATCH_MASTER_KEY"] = "not a key"
	h.start()
	h.env["HOSTWATCH_MASTER_KEY_FILE"] = h.keyFile
	h.start()
	delete(h.env, "HOSTWATCH_MASTER_KEY")
	remember()
	delete(h.env, "HOSTWATCH_MASTER_KEY_FILE")
	if err := os.Chmod(h.keyFile, 0o644); err != nil {
		t.Fatal(err)
	}
	h.start()
	if len(h.lastError) != 3 {
		t.Fatalf("errors %q", h.lastError)
	}

	places := map[string][]byte{"logs": h.logs.Bytes(), "errors": []byte(strings.Join(h.lastError, "\n"))}
	scan := func(when string) {
		files, err := os.ReadDir(h.data)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			data, err := os.ReadFile(filepath.Join(h.data, f.Name()))
			if err != nil {
				t.Fatal(err)
			}
			places[when+" "+f.Name()] = data
		}
	}
	scan("open")
	for _, name := range []string{"open hostwatch.db", "open hostwatch.db-wal", "open metrics.db"} {
		if len(places[name]) == 0 {
			t.Fatalf("%s is empty or absent", name)
		}
	}
	if err := h.db.Close(); err != nil {
		t.Fatal(err)
	}
	scan("closed")
	if h.logs.Len() == 0 {
		t.Fatal("nothing was logged")
	}
	for place, data := range places {
		for _, raw := range keys {
			for i, form := range forms(raw) {
				if bytes.Contains(data, form) {
					t.Fatalf("form %d of a master key in %s", i, place)
				}
			}
		}
		for _, plain := range plaintexts {
			if bytes.Contains(data, []byte(plain)) {
				t.Fatalf("plaintext in %s", place)
			}
		}
	}
	if len(keys) != 3 || slices.ContainsFunc(keys, func(k []byte) bool { return len(k) != 32 }) {
		t.Fatal("no keys scanned")
	}
}

func TestNFR_14_F3_03_StartNeverPrintsAKeyPutInTheFileVariable(t *testing.T) {
	text := newHub(t).mustStart().Recovery()
	for name, folder := range map[string]func(h *hubDirs) string{
		"working folder is the backup folder": func(h *hubDirs) string { return filepath.Join(h.data, "backups") },
		"working folder is the data folder":   func(h *hubDirs) string { return h.data },
		"working folder is elsewhere":         func(h *hubDirs) string { return h.t.TempDir() },
	} {
		for _, value := range []string{text, "B" + text[1:], text[:37]} {
			t.Run(name, func(t *testing.T) {
				h := newHub(t)
				cwd := folder(h)
				if err := os.MkdirAll(cwd, 0o700); err != nil {
					t.Fatal(err)
				}
				t.Chdir(cwd)
				h.env["HOSTWATCH_MASTER_KEY_FILE"] = value
				_, err := h.start()
				if err == nil {
					t.Fatal("started")
				}
				for _, part := range strings.Split(value, "-") {
					if strings.Contains(err.Error()+h.logs.String(), part) && len(part) == 4 {
						t.Fatalf("shows %q: %v\n%s", part, err, h.logs)
					}
				}
			})
		}
	}
}

func (h *hubDirs) warnings() []string {
	var out []string
	for line := range strings.Lines(h.logs.String()) {
		if strings.Contains(line, "level=WARN") {
			out = append(out, line)
		}
	}
	h.logs.Reset()
	return out
}

func TestFR_HUB_04_F3_08_AChangedKeyIsWarnedAboutWithThePreviousID(t *testing.T) {
	h := newHub(t)
	first := h.mustStart()
	h.mustStart()
	if got := h.warnings(); len(got) != 0 {
		t.Fatalf("first and second start warned: %q", got)
	}
	h.move(h.keyFile, h.keyFile+".old")
	second := h.mustStart()
	h.want("ok", second, first, second)
	got := h.warnings()
	if len(got) != 1 {
		t.Fatalf("warnings %q", got)
	}
	for _, want := range []string{"previous_key_id=" + first.ID(), "key_id=" + second.ID(), "put the previous key back", "store the new recovery key"} {
		if !strings.Contains(got[0], want) {
			t.Fatalf("%q lacks %q", got[0], want)
		}
	}
	h.mustStart()
	if got := h.warnings(); len(got) != 0 {
		t.Fatalf("warned again with nothing changed: %q", got)
	}

	h.storeSecrets(second)
	h.move(h.keyFile, h.keyFile+".second")
	third := h.mustStart()
	if got := h.warnings(); len(got) != 1 || !strings.Contains(got[0], "previous_key_id="+second.ID()) || !strings.Contains(got[0], "key_state=missing") {
		t.Fatalf("warnings %q", got)
	}
	h.mustStart()
	if got := h.warnings(); len(got) != 1 || !strings.Contains(got[0], "need to be entered again") ||
		!strings.Contains(got[0], "key_id="+third.ID()) || strings.Contains(got[0], "previous") {
		t.Fatalf("warnings %q", got)
	}
}

func TestFR_SETUP_01_F3_10_StartRefusesAKeyInTheDataFolder(t *testing.T) {
	outside := newHub(t).mustStart()
	for name, place := range map[string]func(h *hubDirs){
		"config folder is the data folder":  func(h *hubDirs) { h.config = h.data },
		"config folder below the data":      func(h *hubDirs) { h.config = filepath.Join(h.data, "etc") },
		"env key with the folders the same": func(h *hubDirs) { h.config = h.data; h.env["HOSTWATCH_MASTER_KEY"] = outside.Recovery() },
		"env file inside the data": func(h *hubDirs) {
			path := filepath.Join(h.data, "docker-secret")
			if err := os.WriteFile(path, []byte(outside.Recovery()), 0o600); err != nil {
				h.t.Fatal(err)
			}
			h.env["HOSTWATCH_MASTER_KEY_FILE"] = path
		},
		"config folder links into the data": func(h *hubDirs) {
			if err := os.Symlink(h.data, h.config); err != nil {
				h.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHub(t)
			h.write("UPDATE backup_settings SET local_dir = ?", t.TempDir())
			place(h)
			before := h.meta()
			_, err := h.start()
			advice := ": use a config folder outside it"
			if name == "env file inside the data" {
				advice = ": move the key"
			}
			if err == nil || !strings.Contains(err.Error(), "is inside "+h.data) || !strings.HasSuffix(err.Error(), advice) {
				t.Fatalf("error %v", err)
			}
			if _, err := os.Stat(filepath.Join(h.config, "master.key")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("a key was created in the data folder: %v", err)
			}
			if h.meta() != before {
				t.Fatal("database changed")
			}
		})
	}
	t.Run("data below the config folder is fine", func(t *testing.T) {
		h := newHub(t)
		h.config = filepath.Dir(h.data)
		h.mustStart()
	})
}

func TestFR_HUB_04_F3_08_ScanReadsTheFingerprintFromTheCiphertext(t *testing.T) {
	t.Run("key id columns left empty", func(t *testing.T) {
		h := newHub(t)
		k := h.mustStart()
		h.storeSecrets(k)
		h.write("UPDATE notification_channels SET key_id = NULL")
		h.write("UPDATE backup_settings SET s3_key_id = NULL")
		h.write("UPDATE hub_settings SET heartbeat_key_id = 'stale'")
		h.mustStart()
		h.want("ok", k, k)
		if got := h.flags(); got != "00 00" {
			t.Fatalf("readable secrets flagged: %q", got)
		}
	})
	t.Run("ciphertext replaced but the column still names the old key", func(t *testing.T) {
		h := newHub(t)
		old := h.mustStart()
		h.storeSecrets(old)
		h.move(h.keyFile, h.keyFile+".old")
		fresh := h.mustStart()
		h.write("UPDATE backup_settings SET s3_secret_enc = ?, s3_needs_reentry = 0", fresh.Seal(secrets.S3Secret(), []byte("x")))
		h.move(h.keyFile+".old", h.keyFile)
		h.mustStart()
		h.want("mismatch", old, old, fresh)
		if got := h.flags(); got != "00 10" {
			t.Fatalf("flags %q", got)
		}
	})
	t.Run("empty ciphertext", func(t *testing.T) {
		h := newHub(t)
		k := h.mustStart()
		h.storeSecrets(k)
		h.write("UPDATE notification_channels SET config_enc = x''")
		h.write("UPDATE backup_settings SET s3_secret_enc = x''")
		h.write("UPDATE hub_settings SET heartbeat_url_enc = x'01'")
		h.mustStart()
		if got := h.flags(); got != "11 11" {
			t.Fatalf("flags %q", got)
		}
	})
}

func TestFR_HUB_04_F3_03_AnEmptyKeyVariableDoesNotCreateANewKey(t *testing.T) {
	for _, name := range []string{"HOSTWATCH_MASTER_KEY", "HOSTWATCH_MASTER_KEY_FILE"} {
		t.Run(name, func(t *testing.T) {
			h := newHub(t)
			k, err := secrets.Create(context.Background(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			h.env["HOSTWATCH_MASTER_KEY"] = k.Recovery()
			h.storeSecrets(h.mustStart())
			before := h.meta() + h.flags()
			delete(h.env, "HOSTWATCH_MASTER_KEY")
			h.env[name] = ""
			if _, err := h.start(); err == nil || !strings.Contains(err.Error(), name+" is set but empty") {
				t.Fatalf("error %v", err)
			}
			if _, err := os.Stat(h.keyFile); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("a key was created: %v", err)
			}
			if h.meta()+h.flags() != before {
				t.Fatal("database changed")
			}
		})
	}
}

func restrict(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads and writes anywhere")
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
}

func TestFR_HUB_04_F3_08_AnUnreadableConfigFolderIsNotAMissingKey(t *testing.T) {
	h := newHub(t)
	h.storeSecrets(h.mustStart())
	before := h.meta() + h.flags()
	restrict(t, h.config, 0)
	if _, _, err := secrets.Load(h.config, func(string) (string, bool) { return "", false }); err == nil || errors.Is(err, secrets.ErrNoKey) {
		t.Fatalf("Load: %v", err)
	}
	if _, err := h.start(); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("start: %v", err)
	}
	if h.meta()+h.flags() != before {
		t.Fatal("database changed")
	}
}

func TestFR_HUB_04_F3_09_LostKeyIsRecordedBeforeANewOneIsMade(t *testing.T) {
	h := newHub(t)
	k := h.mustStart()
	h.storeSecrets(k)
	h.move(h.keyFile, h.keyFile+".old")
	restrict(t, h.config, 0o500)
	if _, err := h.start(); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("start: %v", err)
	}
	h.want("missing", k, k)
}

func TestFR_SETUP_01_FR_BACKUP_01_ABackupFolderThatHangsDoesNotHoldUpTheStart(t *testing.T) {
	h := newHub(t)
	check, patience, hang := checkOutside, folderPatience, make(chan struct{})
	checked := make(chan struct{})
	t.Cleanup(func() {
		close(hang)
		<-checked
		checkOutside, folderPatience = check, patience
	})
	folderPatience = 10 * time.Millisecond
	checkOutside = func(folder, configDir string, lookup func(string) (string, bool)) error {
		if folder != h.data {
			<-hang
			close(checked)
		}
		return check(folder, configDir, lookup)
	}
	if _, err := h.start(); err != nil || !strings.Contains(h.logs.String(), "the backup folder does not answer") {
		t.Fatal(err, h.logs)
	}
}
