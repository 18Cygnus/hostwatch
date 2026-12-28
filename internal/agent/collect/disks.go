package collect

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
)

const (
	statfsTimeout = 2 * time.Second
	maxMountRunes = 255
	maxWarnRunes  = 1000
	peakWindow    = 30 * time.Minute
)

var (
	errHung = errors.New("statfs did not return in time")

	realFilesystems = []string{
		"ext2", "ext3", "ext4", "xfs", "btrfs", "zfs", "f2fs", "vfat", "exfat", "ntfs", "ntfs3", "fuseblk",
		"jfs", "reiserfs", "nilfs2", "bcachefs", "nfs", "nfs4", "cifs", "smb3", "ceph", "virtiofs", "9p",
	}

	mountEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
)

type mount struct{ name, path, root, device, fstype string }

type peak struct {
	at   time.Time
	used float64
}

type statResult struct {
	stat syscall.Statfs_t
	err  error
}

func (c *Collector) mounts() []mount {
	lines, err := c.lines("self/mountinfo")
	visible := map[string]mount{}
	parsed := 0
	for _, line := range lines {
		left, right, ok := strings.Cut(line, " - ")
		f := strings.Split(left, " ")
		if !ok || len(f) < 5 {
			continue
		}
		parsed++
		path := mountEscapes.Replace(f[4])
		name, ok := c.hostName(path)
		if ok {
			fstype, _, _ := strings.Cut(right, " ")
			visible[name] = mount{name: name, path: path, root: f[3], device: f[2], fstype: fstype}
		}
	}
	if parsed == 0 {
		c.warn("self/mountinfo", cmp.Or(err, errUnparsed))
	}
	byDevice := map[string]mount{}
	for _, m := range visible {
		old, seen := byDevice[m.device]
		if slices.Contains(realFilesystems, m.fstype) && (!seen || preferred(m, old) < 0) {
			byDevice[m.device] = m
		}
	}
	return slices.SortedFunc(maps.Values(byDevice), func(a, b mount) int { return strings.Compare(a.name, b.name) })
}

func (c *Collector) hostName(path string) (string, bool) {
	if c.RootFS == "/" {
		return path, true
	}
	rest, ok := strings.CutPrefix(path, c.RootFS)
	if !ok || (rest != "" && rest[0] != '/') {
		return "", false
	}
	return cmp.Or(rest, "/"), true
}

func preferred(a, b mount) int {
	last := func(m mount) int {
		switch {
		case proto.FromFileManager(m.name):
			return 2
		case m.name == "/" || m.root == "/":
			return 0
		}
		return 1
	}
	return cmp.Or(last(a)-last(b), len(a.name)-len(b.name), strings.Compare(a.name, b.name))
}

func (c *Collector) disks(ctx context.Context) []proto.Disk {
	ctx, cancel := context.WithTimeout(ctx, statfsTimeout)
	defer cancel()
	mounts := c.mounts()
	maps.DeleteFunc(c.pending, func(_ string, result chan statResult) bool { return len(result) > 0 })
	var failed []error
	started := map[string]chan statResult{}
	for _, m := range mounts {
		if _, hung := c.pending[m.device]; hung {
			failed = append(failed, fmt.Errorf("%s: %w", m.name, errHung))
			continue
		}
		result := make(chan statResult, 1)
		c.pending[m.device], started[m.device] = result, result
		go func(statfs func(string, *syscall.Statfs_t) error, path string) {
			var r statResult
			r.err = statfs(path, &r.stat)
			result <- r
		}(c.statfs, m.path)
	}
	var disks []proto.Disk
	for _, m := range mounts {
		result, ok := started[m.device]
		if !ok {
			continue
		}
		r, ok := await(ctx, result)
		if !ok {
			failed = append(failed, fmt.Errorf("%s: %w", m.name, errHung))
			continue
		}
		delete(c.pending, m.device)
		if r.err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", m.name, r.err))
		} else if d, ok := disk(m.name, &r.stat); ok {
			disks = append(disks, d)
		}
	}
	if len(failed) > 0 {
		c.warn("statfs", fmt.Errorf("%d mounts failed: %.*s", len(failed), maxWarnRunes, errors.Join(failed...)))
	}
	return c.limit(disks)
}

func await(ctx context.Context, result <-chan statResult) (statResult, bool) {
	select {
	case r := <-result:
		return r, true
	case <-ctx.Done():
	}
	select {
	case r := <-result:
		return r, true
	default:
		return statResult{}, false
	}
}

func disk(name string, st *syscall.Statfs_t) (proto.Disk, bool) {
	unit := int64(st.Frsize)
	if unit <= 0 || st.Blocks == 0 || st.Blocks > uint64(math.MaxInt64/unit) || st.Bfree > st.Blocks {
		return proto.Disk{}, false
	}
	used := int64(st.Blocks-st.Bfree) * unit
	free := int64(min(st.Bavail, st.Blocks)) * unit
	runes := []rune(strings.ToValidUTF8(name, "\uFFFD"))
	return proto.Disk{
		Mount:      string(runes[:min(len(runes), maxMountRunes)]),
		TotalBytes: int64(st.Blocks) * unit,
		UsedBytes:  &used,
		FreeBytes:  &free,
	}, true
}

func (c *Collector) remember(disks []proto.Disk) {
	now := c.Clock.Now()
	for _, d := range disks {
		used := float64(*d.UsedBytes) / max(float64(*d.UsedBytes)+float64(*d.FreeBytes), 1)
		kept := c.recent[d.Mount]
		for len(kept) > 0 && kept[len(kept)-1].used <= used {
			kept = kept[:len(kept)-1]
		}
		kept = append(kept, peak{now, used})
		for now.Sub(kept[0].at).Abs() > peakWindow {
			kept = kept[1:]
		}
		c.recent[d.Mount] = kept
	}
	maps.DeleteFunc(c.recent, func(_ string, kept []peak) bool { return now.Sub(kept[len(kept)-1].at).Abs() > peakWindow })
}

func (c *Collector) limit(disks []proto.Disk) []proto.Disk {
	byName := func(a, b proto.Disk) int { return strings.Compare(a.Mount, b.Mount) }
	slices.SortStableFunc(disks, byName)
	disks = slices.CompactFunc(disks, func(a, b proto.Disk) bool { return a.Mount == b.Mount })
	c.remember(disks)
	if len(disks) <= proto.MaxDisks {
		return disks
	}
	rank := func(d proto.Disk) float64 {
		if d.Mount == "/" {
			return 2
		}
		return c.recent[d.Mount][0].used
	}
	slices.SortStableFunc(disks, func(a, b proto.Disk) int { return cmp.Compare(rank(b), rank(a)) })
	disks = disks[:proto.MaxDisks]
	slices.SortFunc(disks, byName)
	return disks
}
