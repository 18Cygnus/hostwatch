package ingest

import (
	"cmp"
	"context"

	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func hostFacts(agentVersion string, h *proto.HostInfo) storeconfig.Facts {
	f := storeconfig.Facts{
		OS:           *cmp.Or(h.OSName, new(string)),
		Arch:         h.Arch,
		AgentVersion: agentVersion,
		Cores:        h.Cores,
		RAMBytes:     *cmp.Or(h.RAMTotalBytes, new(int64)),
		DiskBytes:    *cmp.Or(h.DiskTotalBytes, new(int64)),
	}
	if len(h.Addresses) > 0 {
		f.Address = h.Addresses[0]
	}
	return f
}

func (s *Service) setFacts(ctx context.Context, hostID string, old, next storeconfig.Facts) error {
	next.OS = cmp.Or(next.OS, old.OS)
	next.Arch = cmp.Or(next.Arch, old.Arch)
	next.RAMBytes = cmp.Or(next.RAMBytes, old.RAMBytes)
	next.DiskBytes = cmp.Or(next.DiskBytes, old.DiskBytes)
	next.Address = cmp.Or(old.Address, next.Address)
	if next == old {
		return nil
	}
	return s.db.Hostwatch.Writer.Do(context.WithoutCancel(ctx), func(tx *sqlitex.Tx) error {
		return storeconfig.SetHostFacts(context.WithoutCancel(ctx), tx, hostID, next, s.clock.Now().Unix())
	})
}
