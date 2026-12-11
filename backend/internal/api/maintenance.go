package api

import (
	"context"
	"time"

	"magnetbox/internal/engine"
	"magnetbox/internal/store"
)

// startMaintenance runs housekeeping in the background: expired trash entries
// are purged and completed downloads are appended to the history table once.
func (s *Server) startMaintenance(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		s.maintenanceTick(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.maintenanceTick(ctx)
			}
		}
	}()
}

func (s *Server) maintenanceTick(ctx context.Context) {
	s.purgeExpiredTrash(ctx)
	s.recordCompletedHistory(ctx)
	s.sweepUploadSessions()
}

func (s *Server) purgeExpiredTrash(ctx context.Context) {
	items, err := s.st.PurgeExpiredTrash(ctx)
	if err != nil {
		s.log.Warn("purging expired trash", "err", err)
		return
	}
	for _, item := range items {
		if err := s.removeTrashFiles(item); err != nil {
			s.log.Warn("removing expired trash file", "id", item.ID, "err", err)
		} else {
			s.log.Info("expired trash purged", "id", item.ID, "name", item.Name)
		}
	}
}

// recordCompletedHistory appends finished downloads to the history table once.
// It records both StatusCompleted and StatusSeeding tasks that have finished
// downloading (Completed >= Total), because tasks with SeedRatio=0 stay
// seeding forever and would otherwise never be recorded.
func (s *Server) recordCompletedHistory(ctx context.Context) {
	for _, snap := range s.mg.List(false) {
		// Record both completed and seeding tasks that have finished downloading
		if snap.Status != engine.StatusCompleted && snap.Status != engine.StatusSeeding {
			continue
		}
		// Only record if download is actually complete
		if snap.TotalSize > 0 && snap.CompletedSize < snap.TotalSize {
			continue
		}
		kind := snap.Kind
		if kind != engine.KindBT && kind != engine.KindHTTP {
			continue
		}
		if snap.URI == "" && snap.InfoHash == "" {
			continue
		}
		exists, err := s.st.HistoryExists(ctx, kind, snap.URI, snap.InfoHash)
		if err != nil {
			s.log.Warn("checking download history", "id", snap.ID, "err", err)
			continue
		}
		if exists {
			continue
		}
		_, err = s.st.InsertHistory(ctx, store.HistoryItem{
			Kind: kind, URI: snap.URI, Name: snap.Name,
			InfoHash: snap.InfoHash, TotalSize: snap.TotalSize, FinishedAt: time.Now(),
		})
		if err != nil {
			s.log.Warn("recording download history", "id", snap.ID, "err", err)
			continue
		}
		s.log.Info("download history recorded", "id", snap.ID, "kind", kind, "name", snap.Name)
	}
}
