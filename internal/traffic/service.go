package traffic

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"traffiqueu/internal/googleapi"
	"traffiqueu/internal/store"
)

// DueSlot is one scheduled slot that should run now.
type DueSlot struct {
	Direction   string    `json:"direction"`
	LocalDate   string    `json:"local_date"`
	ScheduledAt time.Time `json:"scheduled_at"` // UTC
}

// Service schedules and executes traffic measurements.
type Service struct {
	Store  *store.Store
	Routes googleapi.RoutesClient
	Now    func() time.Time
	Logf   func(format string, args ...any)

	wg sync.WaitGroup
}

// NewService creates a measurement service. now defaults to time.Now.
func NewService(st *store.Store, routes googleapi.RoutesClient, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{
		Store:  st,
		Routes: routes,
		Now:    now,
		Logf:   log.Printf,
	}
}

// DueSlots returns the schedule slots whose minute matches now in the config's
// timezone. Weekdays are Monday-Friday. Windows are start-inclusive and
// end-exclusive; a tick outside a slot minute returns nothing, so missed slots
// are never backfilled.
func DueSlots(cfg store.Config, now time.Time) ([]DueSlot, error) {
	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return nil, fmt.Errorf("load timezone %q: %w", cfg.Timezone, err)
	}
	local := now.In(loc)
	wd := local.Weekday()
	if wd == time.Saturday || wd == time.Sunday {
		return nil, nil
	}
	minute := local.Hour()*60 + local.Minute()
	var out []DueSlot
	addDirection := func(direction, startRaw, endRaw string) error {
		start, err := store.ParseClock(startRaw)
		if err != nil {
			return err
		}
		end, err := store.ParseClock(endRaw)
		if err != nil {
			return err
		}
		interval := cfg.IntervalMinutes
		if interval <= 0 {
			return fmt.Errorf("invalid interval %d", interval)
		}
		if minute < start || minute >= end || (minute-start)%interval != 0 {
			return nil
		}
		slotLocal := time.Date(local.Year(), local.Month(), local.Day(), minute/60, minute%60, 0, 0, loc)
		out = append(out, DueSlot{
			Direction:   direction,
			LocalDate:   slotLocal.Format("2006-01-02"),
			ScheduledAt: slotLocal.UTC(),
		})
		return nil
	}
	if err := addDirection("morning", cfg.MorningStart, cfg.MorningEnd); err != nil {
		return nil, err
	}
	if err := addDirection("evening", cfg.EveningStart, cfg.EveningEnd); err != nil {
		return nil, err
	}
	return out, nil
}

// NextSlot returns the next scheduled weekday slot strictly after now in the
// config's timezone. It returns nil when no upcoming slot can be found.
func NextSlot(cfg store.Config, now time.Time) (*DueSlot, error) {
	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return nil, fmt.Errorf("load timezone %q: %w", cfg.Timezone, err)
	}
	if cfg.IntervalMinutes <= 0 {
		return nil, fmt.Errorf("invalid interval %d", cfg.IntervalMinutes)
	}
	type window struct {
		direction        string
		startRaw, endRaw string
	}
	windows := []window{
		{direction: "morning", startRaw: cfg.MorningStart, endRaw: cfg.MorningEnd},
		{direction: "evening", startRaw: cfg.EveningStart, endRaw: cfg.EveningEnd},
	}
	parsed := make([]struct {
		direction  string
		start, end int
	}, 0, len(windows))
	for _, w := range windows {
		start, err := store.ParseClock(w.startRaw)
		if err != nil {
			return nil, err
		}
		end, err := store.ParseClock(w.endRaw)
		if err != nil {
			return nil, err
		}
		if start >= end {
			return nil, fmt.Errorf("%s window start must be before end", w.direction)
		}
		parsed = append(parsed, struct {
			direction  string
			start, end int
		}{direction: w.direction, start: start, end: end})
	}
	localNow := now.In(loc)
	baseDay := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	for offset := 0; offset < 8; offset++ {
		day := baseDay.AddDate(0, 0, offset)
		wd := day.Weekday()
		if wd == time.Saturday || wd == time.Sunday {
			continue
		}
		var best *DueSlot
		for _, w := range parsed {
			for minute := w.start; minute < w.end; minute += cfg.IntervalMinutes {
				slotLocal := time.Date(day.Year(), day.Month(), day.Day(), minute/60, minute%60, 0, 0, loc)
				if !slotLocal.After(now) {
					continue
				}
				cand := DueSlot{
					Direction:   w.direction,
					LocalDate:   day.Format("2006-01-02"),
					ScheduledAt: slotLocal.UTC(),
				}
				if best == nil || cand.ScheduledAt.Before(best.ScheduledAt) {
					c := cand
					best = &c
				}
			}
		}
		if best != nil {
			return best, nil
		}
	}
	return nil, nil
}

// TriggerRunNow queues immediate manual morning and evening runs for cfg.
// Manual runs are stored like any other run with trigger="manual"; they do not
// alter the recurring schedule.
func (s *Service) TriggerRunNow(ctx context.Context, cfg store.Config) ([]store.Run, error) {
	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return nil, fmt.Errorf("load timezone %q: %w", cfg.Timezone, err)
	}
	now := s.Now().UTC()
	localDate := now.In(loc).Format("2006-01-02")
	base := now.Truncate(time.Second)
	runs := make([]store.Run, 0, 2)
	for _, direction := range []string{"morning", "evening"} {
		var runID int64
		created := false
		for attempt := 0; attempt < 3 && !created; attempt++ {
			slot := base.Add(time.Duration(attempt) * time.Second)
			runID, created, err = s.Store.CreateRunIfAbsentWithTrigger(ctx, cfg.ID, direction, slot, localDate, now, "manual")
			if err != nil {
				return runs, err
			}
		}
		if !created {
			return runs, fmt.Errorf("could not schedule manual %s run", direction)
		}
		run, err := s.Store.GetRun(ctx, runID)
		if err != nil {
			return runs, err
		}
		runs = append(runs, run)
		s.wg.Add(1)
		go func(id int64) {
			defer s.wg.Done()
			if err := s.ExecuteRun(ctx, id); err != nil && s.Logf != nil {
				s.Logf("[measurement] manual run %d failed: %v", id, err)
			}
		}(runID)
	}
	return runs, nil
}

// RunLoop ticks the scheduler until ctx is canceled. It evaluates the schedule
// immediately on start, then at interval.
func (s *Service) RunLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	s.tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick(ctx)
		}
	}
}

func (s *Service) tick(ctx context.Context) {
	if _, err := s.ScheduleDue(ctx, s.Now()); err != nil && s.Logf != nil {
		s.Logf("[scheduler] schedule tick failed: %v", err)
	}
	_ = s.Store.DeleteExpiredSessions(ctx)
}

// ScheduleDue inserts a run for each due slot not already scheduled and starts
// its execution in the background. It returns the IDs of newly created runs.
func (s *Service) ScheduleDue(ctx context.Context, now time.Time) ([]int64, error) {
	configs, err := s.Store.ListConfigs(ctx)
	if err != nil {
		return nil, err
	}
	var created []int64
	for _, cfg := range configs {
		if !cfg.Enabled {
			continue
		}
		slots, err := DueSlots(cfg, now)
		if err != nil {
			if s.Logf != nil {
				s.Logf("[scheduler] config %d: %v", cfg.ID, err)
			}
			continue
		}
		for _, slot := range slots {
			id, ok, err := s.Store.CreateRunIfAbsent(ctx, cfg.ID, slot.Direction, slot.ScheduledAt, slot.LocalDate, now.UTC())
			if err != nil {
				return created, err
			}
			if !ok {
				continue
			}
			created = append(created, id)
			s.wg.Add(1)
			go func(runID int64) {
				defer s.wg.Done()
				if err := s.ExecuteRun(ctx, runID); err != nil && s.Logf != nil {
					s.Logf("[measurement] run %d failed: %v", runID, err)
				}
			}(id)
		}
	}
	return created, nil
}

// Wait blocks until all background executions started by ScheduleDue finish.
func (s *Service) Wait() {
	s.wg.Wait()
}

// ExecuteRun performs one measurement run, persisting every matrix cell and
// always recording failures with an error and no fabricated durations.
func (s *Service) ExecuteRun(ctx context.Context, runID int64) error {
	run, err := s.Store.GetRun(ctx, runID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	cfg, err := s.Store.GetConfig(ctx, run.ConfigID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		_ = s.Store.FailRun(context.Background(), runID, "load config: "+err.Error(), s.Now())
		return err
	}
	_ = s.Store.StartRun(ctx, runID, s.Now().UTC())

	var travelOrigins, travelDests []store.Place
	if run.Direction == "evening" {
		travelOrigins = cfg.Destinations
		travelDests = cfg.Origins
	} else {
		travelOrigins = cfg.Origins
		travelDests = cfg.Destinations
	}
	goOrigins := toGooglePlaces(travelOrigins)
	goDests := toGooglePlaces(travelDests)

	cells, computeErr := s.Routes.ComputeRouteMatrix(ctx, goOrigins, goDests, run.ScheduledAt)
	byCell := map[[2]int]googleapi.CellResult{}
	for _, c := range cells {
		if c.OriginIndex >= 0 && c.OriginIndex < len(goOrigins) && c.DestinationIndex >= 0 && c.DestinationIndex < len(goDests) {
			byCell[[2]int{c.OriginIndex, c.DestinationIndex}] = c
		}
	}
	defaultError := "route measurement failed"
	if computeErr != nil {
		defaultError = computeErr.Error()
	}

	inputs := make([]store.MeasurementInput, 0, len(cfg.Origins)*len(cfg.Destinations))
	okCount := 0
	var errs []string
	for oi, origin := range cfg.Origins {
		for di, dest := range cfg.Destinations {
			actualOrigin, actualDest := origin, dest
			travelO, travelD := oi, di
			if run.Direction == "evening" {
				actualOrigin, actualDest = dest, origin
				travelO, travelD = di, oi
			}
			cell, found := byCell[[2]int{travelO, travelD}]
			input := store.MeasurementInput{
				OriginIndex:      oi,
				DestinationIndex: di,
				OriginPlaceRef:   actualOrigin.Ref,
				DestinationRef:   actualDest.Ref,
				Status:           "failed",
			}
			if !found {
				input.Error = defaultError
			} else if cell.Status == "ok" && cell.DurationSeconds != nil && *cell.DurationSeconds > 0 {
				input.Status = "ok"
				dur := *cell.DurationSeconds
				input.DurationSeconds = &dur
				if cell.DistanceMeters != nil && *cell.DistanceMeters >= 0 {
					dist := *cell.DistanceMeters
					input.DistanceMeters = &dist
				}
				okCount++
			} else {
				if cell.Error != "" {
					input.Error = cell.Error
				} else {
					input.Error = defaultError
				}
			}
			if input.Status == "failed" {
				errs = append(errs, input.Error)
			}
			inputs = append(inputs, input)
		}
	}

	total := len(inputs)
	failedCount := total - okCount
	status := "ok"
	switch {
	case failedCount == 0 && total > 0:
		status = "ok"
	case okCount == 0:
		status = "failed"
	default:
		status = "partial"
	}
	runError := ""
	if failedCount > 0 {
		if total == 0 {
			runError = defaultError
		} else {
			runError = summarizeErrors(errs, failedCount, total)
		}
	}
	persistCtx := ctx
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		persistCtx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
	}
	if err := s.Store.FinishRun(persistCtx, runID, status, runError, s.Now().UTC(), inputs); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	if computeErr != nil && total == 0 {
		return computeErr
	}
	return nil
}

func toGooglePlaces(places []store.Place) []googleapi.Place {
	out := make([]googleapi.Place, len(places))
	for i, p := range places {
		out[i] = googleapi.Place{
			PlaceID:   p.PlaceID,
			Label:     p.Label,
			Latitude:  p.Latitude,
			Longitude: p.Longitude,
		}
	}
	return out
}

func summarizeErrors(errs []string, failed, total int) string {
	seen := map[string]bool{}
	var unique []string
	for _, e := range errs {
		e = strings.TrimSpace(e)
		if e == "" || seen[e] {
			continue
		}
		seen[e] = true
		unique = append(unique, e)
		if len(unique) >= 5 {
			break
		}
	}
	if len(unique) == 0 {
		return fmt.Sprintf("%d of %d cells failed", failed, total)
	}
	prefix := ""
	if failed != total {
		prefix = fmt.Sprintf("%d of %d cells failed: ", failed, total)
	}
	return prefix + strings.Join(unique, "; ")
}
