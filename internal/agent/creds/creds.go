package creds

import (
	"cmp"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	Version  = 1
	maxBytes = 64 << 10
)

type Credentials struct {
	Version     int       `json:"version"`
	HubURL      string    `json:"hub_url"`
	HostID      string    `json:"host_id"`
	AgentSecret string    `json:"agent_secret"`
	Name        string    `json:"name"`
	EnrolledAt  time.Time `json:"enrolled_at"`
}

type State struct {
	Version     int       `json:"version"`
	State       string    `json:"state"`
	Since       time.Time `json:"since,omitzero"`
	LastOKAt    time.Time `json:"last_ok_at,omitzero"`
	Buffered    int       `json:"buffered"`
	Dropped     int       `json:"dropped"`
	ClockSkewMS int64     `json:"clock_skew_ms"`
}

func StatePath(credsPath string) string { return filepath.Join(filepath.Dir(credsPath), "state.json") }

func Open(path string, log *slog.Logger) (Credentials, error) {
	f, err := os.Open(path)
	if err != nil {
		return Credentials{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Credentials{}, err
	}
	if owner := info.Sys().(*syscall.Stat_t).Uid; owner != uint32(os.Geteuid()) {
		return Credentials{}, fmt.Errorf("%s is owned by uid %d, run the agent as that user or enroll again", path, owner)
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := f.Chmod(0o600); err != nil {
			return Credentials{}, fmt.Errorf("%s is readable by others: %w", path, err)
		}
		log.Warn("credentials file was open to other users, mode set to 0600", "path", path, "mode", info.Mode().Perm().String())
	}
	return decode(path, f)
}

func Read(path string) (Credentials, error) {
	f, err := os.Open(path)
	if err != nil {
		return Credentials{}, err
	}
	defer f.Close()
	return decode(path, f)
}

func decode(path string, r io.Reader) (Credentials, error) {
	var c Credentials
	err := json.UnmarshalRead(io.LimitReader(r, maxBytes), &c)
	visible := func(r rune) bool { return r <= ' ' || r > '~' }
	if err != nil || c.Version != Version || c.HubURL == "" || !strings.HasPrefix(c.HostID, "hst_") ||
		!strings.HasPrefix(c.AgentSecret, "hwa_") || strings.ContainsFunc(c.AgentSecret, visible) {
		return Credentials{}, fmt.Errorf("%s is damaged or from another version, run hw agent enroll --force", path)
	}
	return c, nil
}

func ReadState(path string) (State, error) {
	var s State
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	return s, err
}

func Prepare(path string) error {
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return fmt.Errorf("%s is a directory", path)
	}
	f, err := create(path)
	if err != nil {
		return err
	}
	return cmp.Or(f.Close(), os.Remove(f.Name()))
}

func Save(path string, v any) error {
	f, err := create(path)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.MarshalWrite(f, v)
	if err == nil {
		err = f.Sync()
	}
	if err = cmp.Or(err, f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return cmp.Or(dir.Sync(), dir.Close())
}

func create(path string) (*os.File, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return nil, err
	}
	owner := info.Sys().(*syscall.Stat_t)
	if os.Geteuid() == 0 && owner.Uid != 0 {
		if err := f.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
			return nil, errors.Join(err, f.Close(), os.Remove(f.Name()))
		}
	}
	return f, nil
}
