package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

// RetentionSettings say how long execution history is kept (STO-L4,
// D-101). Zero turns a limit off; both are off by default, so nothing is
// deleted until an admin chooses to.
type RetentionSettings struct {
	// ExecutionDays deletes finished executions older than this.
	ExecutionDays int `json:"execution_days"`
	// ExecutionsPerJob keeps only this many newest executions of each job
	// (and syncs of each inventory).
	ExecutionsPerJob int `json:"executions_per_job"`
}

const retentionSetting = "retention.executions"

// pruneBatch and prunePerPass bound one retention pass.
const (
	pruneBatch   = 500
	prunePerPass = 5000
)

// LoadRetention reads the retention settings. It needs no user.
func (s *Service) LoadRetention(ctx context.Context) (RetentionSettings, error) {
	var r RetentionSettings
	set, err := s.store.GetSetting(ctx, retentionSetting)
	if errors.Is(err, store.ErrNotFound) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	err = json.Unmarshal([]byte(set.Value), &r)
	return r, err
}

// GetRetention returns the retention settings (admin).
func (s *Service) GetRetention(ctx context.Context) (RetentionSettings, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return RetentionSettings{}, err
	}
	return s.LoadRetention(ctx)
}

// SetRetention changes how long execution history is kept (admin).
func (s *Service) SetRetention(ctx context.Context, r RetentionSettings) error {
	if _, err := requireAdmin(ctx); err != nil {
		return err
	}
	var v validator
	v.check(r.ExecutionDays >= 0 && r.ExecutionDays <= 36500, "execution_days", "must be between 0 (no limit) and 36500")
	v.check(r.ExecutionsPerJob >= 0 && r.ExecutionsPerJob <= 1000000, "executions_per_job", "must be between 0 (no limit) and 1000000")
	if err := v.err(); err != nil {
		return err
	}
	before, err := s.LoadRetention(ctx)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(r)
	if _, err := s.store.PutSetting(ctx, retentionSetting, string(raw)); err != nil {
		return err
	}
	s.audit(ctx, "settings.retention.update", "settings", "execution history", nil, map[string]any{
		"execution_days": r.ExecutionDays, "executions_per_job": r.ExecutionsPerJob,
		"was": map[string]any{"execution_days": before.ExecutionDays, "executions_per_job": before.ExecutionsPerJob}})
	return nil
}

// PruneExecutions deletes finished executions, with their results and
// output, that the retention settings no longer keep. It runs without a
// user, a bounded amount per call, and returns how many it deleted.
func (s *Service) PruneExecutions(ctx context.Context) (int, error) {
	r, err := s.LoadRetention(ctx)
	if err != nil || (r.ExecutionDays == 0 && r.ExecutionsPerJob == 0) {
		return 0, err
	}
	deleted := 0
	for deleted < prunePerPass && ctx.Err() == nil {
		var ids []string
		if r.ExecutionDays > 0 {
			cutoff := time.Now().Add(-time.Duration(r.ExecutionDays) * 24 * time.Hour)
			if ids, err = s.store.ListExpiredExecutions(ctx, cutoff, pruneBatch); err != nil {
				return deleted, err
			}
		}
		if len(ids) == 0 && r.ExecutionsPerJob > 0 {
			if ids, err = s.store.ListExcessExecutions(ctx, r.ExecutionsPerJob, pruneBatch); err != nil {
				return deleted, err
			}
		}
		if len(ids) == 0 {
			break
		}
		n := 0
		for _, id := range ids {
			ok, err := s.store.DeleteFinishedExecution(ctx, id)
			if err != nil {
				return deleted, err
			}
			if !ok {
				continue // started again meanwhile? never mind
			}
			n++
			if s.logs != nil {
				if err := s.logs.Delete(ctx, id); err != nil {
					s.logger.Warn("deleting execution output", "execution", id, "error", err)
				}
			}
		}
		deleted += n
		if n == 0 {
			break
		}
	}
	if deleted > 0 {
		s.audit(ctx, "executions.prune", "", "", nil, map[string]any{"deleted": deleted,
			"execution_days": r.ExecutionDays, "executions_per_job": r.ExecutionsPerJob})
	}
	return deleted, nil
}
