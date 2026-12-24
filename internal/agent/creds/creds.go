package creds

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
)

const (
	Version    = 1
	maxBytes   = 64 << 10
	maxIDBytes = 128
	lockWait   = time.Minute
	lockPoll   = 200 * time.Millisecond
	idAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_-"
)

type Credentials struct {
	Version     int       `json:"version"`
	HubURL      string    `json:"hub_url"`
	HostID      string    `json:"host_id"`
	AgentSecret string    `json:"agent_secret"`
	Name        string    `json:"name"`
	EnrolledAt  time.Time `json:"enrolled_at"`
}

type Pending struct {
	HubURL      string       `json:"hub_url"`
	AgentSecret proto.Secret `json:"agent_secret"`
	MachineID   string       `json:"machine_id,omitzero"`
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

func PendingPath(credsPath string) string { return credsPath + ".pending" }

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
	c, err := decode(path, f)
	if err == nil && info.Mode().Perm()&0o077 != 0 {
		if err := f.Chmod(0o600); err != nil {
			return Credentials{}, fmt.Errorf("%s is readable by others: %w", path, err)
		}
		log.Warn("credentials file was open to other users, mode set to 0600", "path", path, "mode", info.Mode().Perm().String())
	}
	return c, err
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
	if err != nil || c.Version != Version || c.HubURL == "" || !Valid(c.HostID, c.AgentSecret) {
		return Credentials{}, fmt.Errorf("%s is damaged or from another version, run hw agent enroll --force", path)
	}
	return c, nil
}

func Valid(hostID, secret string) bool {
	shaped := func(s, prefix string) bool {
		rest, ok := strings.CutPrefix(s, prefix)
		return ok && rest != "" && len(rest) <= maxIDBytes && strings.Trim(rest, idAlphabet) == ""
	}
	return shaped(hostID, "hst_") && shaped(secret, "hwa_")
}

func ReadState(path string) (State, error) {
	var s State
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	return s, err
}

func ReadPending(path string) (Pending, error) {
	data, err := os.ReadFile(path)
	var p Pending
	if json.Unmarshal(data, &p) != nil {
		p = Pending{}
	}
	return p, err
}

func DropPending(path, secret string) {
	if p, err := ReadPending(path); err == nil && string(p.AgentSecret) == secret {
		os.Remove(path)
	}
}

func Lock(ctx context.Context, path string) (func(), error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	elapsed := clock.Stopwatch()
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if errors.Is(err, syscall.EWOULDBLOCK) && elapsed() < lockWait {
			select {
			case <-clock.After(lockPoll):
				continue
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
		f.Close()
		return nil, err
	}
}

func Prepare(path string) error {
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return fmt.Errorf("%s is a directory", path)
	}
	f, err := create(path)
	if err != nil {
		return err
	}
	_, err = f.Write(make([]byte, 4<<10))
	return cmp.Or(err, f.Sync(), f.Close(), os.Remove(f.Name()))
}

func Save(path string, c Credentials) error { return durable(path, c) }

func SavePending(path string, p Pending) error { return durable(path, p) }

func durable(path string, v any) error {
	if err := replace(path, v, (*os.File).Sync); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return cmp.Or(dir.Sync(), dir.Close())
}

func SaveState(path string, s State) error {
	return replace(path, s, func(*os.File) error { return nil })
}

func replace(path string, v any, flush func(*os.File) error) error {
	f, err := create(path)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.MarshalWrite(f, v)
	if err == nil {
		err = flush(f)
	}
	if err = cmp.Or(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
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
	tmp := path + ".tmp"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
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
