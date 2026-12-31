package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Run is one scheduled measurement slot execution.
type Run struct {
	ID          int64      `json:"id"`
	ConfigID    int64      `json:"-"`
	Direction   string     `json:"direction"`
	ScheduledAt time.Time  `json:"scheduled_at"`
	LocalDate   string     `json:"-"`
	Status      string     `json:"status"`
	Error       string     `json:"error"`
	StartedAt   *time.Time `json:"started_at"`
	FinishedAt  *time.Time `json:"finished_at"`
	Trigger     string     `json:"trigger"`
	CreatedAt   time.Time  `json:"-"`
}

// MeasurementInput is a single matrix cell to persist when a run completes.
type MeasurementInput struct {
	OriginIndex      int
	DestinationIndex int
	OriginPlaceRef   int64
	DestinationRef   int64
	DurationSeconds  *int
	DistanceMeters   *int
	Status           string
	Error            string
}

// CreateRunIfAbsent inserts a run for a slot unless one already exists.
// The unique (config_id, direction, scheduled_at) constraint makes scheduling
// idempotent across ticks and process restarts during the same slot minute.
func (s *Store) CreateRunIfAbsent(ctx context.Context, configID int64, direction string, scheduledAtUTC time.Time, localDate string, createdAt time.Time) (int64, bool, error) {
	return s.CreateRunIfAbsentWithTrigger(ctx, configID, direction, scheduledAtUTC, localDate, createdAt, "schedule")
}

// CreateRunIfAbsentWithTrigger inserts a run with an explicit trigger
// ("schedule" or "manual"), still deduplicating on the slot identity.
func (s *Store) CreateRunIfAbsentWithTrigger(ctx context.Context, configID int64, direction string, scheduledAtUTC time.Time, localDate string, createdAt time.Time, trigger string) (int64, bool, error) {
	if trigger != "schedule" && trigger != "manual" {
		return 0, false, errors.New("invalid run trigger")
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO runs (config_id, direction, scheduled_at, local_date, status, error, created_at, trigger)
		VALUES (?, ?, ?, ?, 'running', '', ?, ?)`,
		configID, direction, formatTime(scheduledAtUTC), localDate, formatTime(createdAt), trigger)
	if err != nil {
		return 0, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	if affected == 0 {
		return 0, false, nil
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, false, err
	}
	return id, true, nil
}

// GetRun loads one run.
func (s *Store) GetRun(ctx context.Context, id int64) (Run, error) {
	var r Run
	var scheduledAt, createdAt string
	var startedAt, finishedAt sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, config_id, direction, scheduled_at, local_date, status, error, started_at, finished_at, created_at, trigger
		FROM runs WHERE id = ?`, id).
		Scan(&r.ID, &r.ConfigID, &r.Direction, &scheduledAt, &r.LocalDate, &r.Status, &r.Error, &startedAt, &finishedAt, &createdAt, &r.Trigger)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, err
	}
	r.ScheduledAt = parseTime(scheduledAt)
	r.StartedAt = parseNullTime(startedAt)
	r.FinishedAt = parseNullTime(finishedAt)
	r.CreatedAt = parseTime(createdAt)
	return r, nil
}

// StartRun records when execution began.
func (s *Store) StartRun(ctx context.Context, id int64, startedAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE runs SET started_at = ? WHERE id = ?`, formatTime(startedAt), id)
	return err
}

// FailRun marks a run failed without any fabricated cell durations.
func (s *Store) FailRun(ctx context.Context, id int64, errMsg string, finishedAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE runs SET status = 'failed', error = ?, finished_at = ? WHERE id = ?`,
		truncateError(errMsg), formatTime(finishedAt), id)
	return err
}

// FinishRun atomically stores the run outcome and every matrix cell result.
func (s *Store) FinishRun(ctx context.Context, id int64, status, errMsg string, finishedAt time.Time, cells []MeasurementInput) error {
	if status != "ok" && status != "partial" && status != "failed" {
		return errors.New("invalid run status")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE runs SET status = ?, error = ?, finished_at = ? WHERE id = ?`,
		status, truncateError(errMsg), formatTime(finishedAt), id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO measurements
			(run_id, origin_index, destination_index, origin_place_ref, destination_place_ref,
			 duration_seconds, distance_meters, status, error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range cells {
		if c.Status != "ok" && c.Status != "failed" {
			return errors.New("invalid measurement status")
		}
		var duration, distance any
		if c.Status == "ok" {
			if c.DurationSeconds != nil {
				duration = *c.DurationSeconds
			}
			if c.DistanceMeters != nil {
				distance = *c.DistanceMeters
			}
		}
		if _, err := stmt.ExecContext(ctx, id, c.OriginIndex, c.DestinationIndex, c.OriginPlaceRef, c.DestinationRef,
			duration, distance, c.Status, truncateError(c.Error)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MarkInterruptedRunsFailed resolves runs that were still running when the
// process stopped. They remain visible as failed gaps rather than hanging forever.
func (s *Store) MarkInterruptedRunsFailed(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE runs SET status = 'failed', error = ?, finished_at = ?
		WHERE status = 'running'`, "interrupted by server restart", formatTime(now))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RecentRuns returns the newest runs for a config.
func (s *Store) RecentRuns(ctx context.Context, configID int64, limit int) ([]Run, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, config_id, direction, scheduled_at, local_date, status, error, started_at, finished_at, created_at, trigger
		FROM runs WHERE config_id = ? ORDER BY id DESC LIMIT ?`, configID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []Run{}
	for rows.Next() {
		var r Run
		var scheduledAt, createdAt string
		var startedAt, finishedAt sql.NullString
		if err := rows.Scan(&r.ID, &r.ConfigID, &r.Direction, &scheduledAt, &r.LocalDate, &r.Status, &r.Error,
			&startedAt, &finishedAt, &createdAt, &r.Trigger); err != nil {
			return nil, err
		}
		r.ScheduledAt = parseTime(scheduledAt)
		r.StartedAt = parseNullTime(startedAt)
		r.FinishedAt = parseNullTime(finishedAt)
		r.CreatedAt = parseTime(createdAt)
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

func truncateError(msg string) string {
	msg = strings.TrimSpace(msg)
	if len(msg) > 4000 {
		return msg[:4000]
	}
	return msg
}
