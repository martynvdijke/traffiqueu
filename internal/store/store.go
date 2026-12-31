package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

var ErrNotFound = errors.New("not found")

// Store wraps the SQLite database used by Traffiqueu.
type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS settings (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	morning_start TEXT NOT NULL,
	morning_end TEXT NOT NULL,
	evening_start TEXT NOT NULL,
	evening_end TEXT NOT NULL,
	interval_minutes INTEGER NOT NULL,
	timezone TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

INSERT OR IGNORE INTO settings
	(id, morning_start, morning_end, evening_start, evening_end, interval_minutes, timezone, updated_at)
VALUES
	(1, '07:00', '09:00', '16:00', '18:00', 15, 'Europe/Amsterdam', strftime('%Y-%m-%dT%H:%M:%SZ', 'now'));

CREATE TABLE IF NOT EXISTS places (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	google_place_id TEXT NOT NULL,
	label TEXT NOT NULL,
	latitude REAL NOT NULL,
	longitude REAL NOT NULL,
	UNIQUE(google_place_id, label, latitude, longitude)
);

CREATE TABLE IF NOT EXISTS configs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
	timezone TEXT NOT NULL,
	morning_start TEXT NOT NULL,
	morning_end TEXT NOT NULL,
	evening_start TEXT NOT NULL,
	evening_end TEXT NOT NULL,
	interval_minutes INTEGER NOT NULL CHECK (interval_minutes > 0),
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	deleted_at TEXT
);

CREATE TABLE IF NOT EXISTS config_places (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	config_id INTEGER NOT NULL REFERENCES configs(id) ON DELETE CASCADE,
	kind TEXT NOT NULL CHECK (kind IN ('origin', 'destination')),
	position INTEGER NOT NULL,
	place_ref INTEGER NOT NULL REFERENCES places(id),
	UNIQUE (config_id, kind, position)
);

CREATE INDEX IF NOT EXISTS idx_config_places_config ON config_places(config_id, kind, position);

CREATE TABLE IF NOT EXISTS runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	config_id INTEGER NOT NULL REFERENCES configs(id) ON DELETE CASCADE,
	direction TEXT NOT NULL CHECK (direction IN ('morning', 'evening')),
	scheduled_at TEXT NOT NULL,
	local_date TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'ok', 'partial', 'failed')),
	error TEXT NOT NULL DEFAULT '',
	started_at TEXT,
	finished_at TEXT,
	created_at TEXT NOT NULL,
	trigger TEXT NOT NULL DEFAULT 'schedule' CHECK (trigger IN ('schedule', 'manual')),
	UNIQUE (config_id, direction, scheduled_at)
);

CREATE INDEX IF NOT EXISTS idx_runs_config_date ON runs(config_id, local_date);
CREATE INDEX IF NOT EXISTS idx_runs_status ON runs(status);

CREATE TABLE IF NOT EXISTS measurements (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	origin_index INTEGER NOT NULL,
	destination_index INTEGER NOT NULL,
	origin_place_ref INTEGER NOT NULL REFERENCES places(id),
	destination_place_ref INTEGER NOT NULL REFERENCES places(id),
	duration_seconds INTEGER,
	distance_meters INTEGER,
	status TEXT NOT NULL CHECK (status IN ('ok', 'failed')),
	error TEXT NOT NULL DEFAULT '',
	UNIQUE (run_id, origin_index, destination_index)
);

CREATE INDEX IF NOT EXISTS idx_measurements_run ON measurements(run_id);
CREATE INDEX IF NOT EXISTS idx_measurements_pair ON measurements(origin_index, destination_index);

CREATE TABLE IF NOT EXISTS web_sessions (
	id TEXT PRIMARY KEY,
	expiry INTEGER NOT NULL,
	subject TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	username TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
`

// Open opens (and initializes) the SQLite database at path. Use ":memory:" in tests.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("database path is empty")
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	dsn := path + sep + "_fk=1&_busy_timeout=5000&_journal_mode=WAL&_synchronous=NORMAL&_cache_size=-20000"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	if path == ":memory:" || strings.Contains(path, "mode=memory") {
		// A plain :memory: database is per-connection; keep one connection so the
		// schema and data stay visible for the lifetime of the store.
		db.SetMaxOpenConns(1)
	} else {
		db.SetMaxOpenConns(8)
		db.SetMaxIdleConns(8)
		db.SetConnMaxLifetime(5 * time.Minute)
	}
	if _, err := db.Exec("PRAGMA temp_store=MEMORY"); err != nil {
		db.Close()
		return nil, fmt.Errorf("sqlite pragma: %w", err)
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init sqlite schema: %w", err)
	}
	// v1.0.x databases predate runs.trigger. SQLite has no ADD COLUMN IF NOT
	// EXISTS, so ignore the duplicate-column error.
	if _, err := db.Exec(`ALTER TABLE runs ADD COLUMN trigger TEXT NOT NULL DEFAULT 'schedule' CHECK (trigger IN ('schedule', 'manual'))`); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
		db.Close()
		return nil, fmt.Errorf("migrate runs.trigger: %w", err)
	}
	return &Store{db: db}, nil
}

// Close closes the underlying database.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// DB exposes the database handle for tests and maintenance helpers.
func (s *Store) DB() *sql.DB { return s.db }

// Schedule is the schedule definition shared by global defaults and configs.
type Schedule struct {
	MorningStart    string    `json:"morning_start"`
	MorningEnd      string    `json:"morning_end"`
	EveningStart    string    `json:"evening_start"`
	EveningEnd      string    `json:"evening_end"`
	IntervalMinutes int       `json:"interval_minutes"`
	Timezone        string    `json:"timezone"`
	UpdatedAt       time.Time `json:"-"`
}

// Place is a Google Places location stored with its stable place id and coordinates.
type Place struct {
	Ref       int64   `json:"-"`
	PlaceID   string  `json:"place_id"`
	Label     string  `json:"label"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// Config is one origin × destination measurement configuration.
type Config struct {
	ID              int64     `json:"id"`
	Name            string    `json:"name"`
	Enabled         bool      `json:"enabled"`
	Timezone        string    `json:"timezone"`
	MorningStart    string    `json:"morning_start"`
	MorningEnd      string    `json:"morning_end"`
	EveningStart    string    `json:"evening_start"`
	EveningEnd      string    `json:"evening_end"`
	IntervalMinutes int       `json:"interval_minutes"`
	Origins         []Place   `json:"origins"`
	Destinations    []Place   `json:"destinations"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// Schedule returns the config's schedule in the shared shape.
func (c Config) Schedule() Schedule {
	return Schedule{
		MorningStart:    c.MorningStart,
		MorningEnd:      c.MorningEnd,
		EveningStart:    c.EveningStart,
		EveningEnd:      c.EveningEnd,
		IntervalMinutes: c.IntervalMinutes,
		Timezone:        c.Timezone,
		UpdatedAt:       c.UpdatedAt,
	}
}

const timeLayout = time.RFC3339

func formatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

func parseTime(raw string) time.Time {
	t, err := time.Parse(timeLayout, raw)
	if err != nil {
		return time.Time{}
	}
	return t
}

func parseNullTime(ns sql.NullString) *time.Time {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	t := parseTime(ns.String)
	if t.IsZero() {
		return nil
	}
	return &t
}

// ParseClock parses an HH:MM 24-hour clock into minutes since midnight.
func ParseClock(raw string) (int, error) {
	if len(raw) != 5 || raw[2] != ':' {
		return 0, fmt.Errorf("time %q must use HH:MM", raw)
	}
	t, err := time.Parse("15:04", raw)
	if err != nil {
		return 0, fmt.Errorf("time %q must use HH:MM", raw)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// ValidateSchedule validates a schedule definition.
func ValidateSchedule(s Schedule) error {
	if _, err := time.LoadLocation(s.Timezone); err != nil || strings.TrimSpace(s.Timezone) == "" {
		return fmt.Errorf("invalid timezone %q", s.Timezone)
	}
	ms, err := ParseClock(s.MorningStart)
	if err != nil {
		return fmt.Errorf("morning start: %w", err)
	}
	me, err := ParseClock(s.MorningEnd)
	if err != nil {
		return fmt.Errorf("morning end: %w", err)
	}
	if ms >= me {
		return errors.New("morning start must be before morning end")
	}
	es, err := ParseClock(s.EveningStart)
	if err != nil {
		return fmt.Errorf("evening start: %w", err)
	}
	ee, err := ParseClock(s.EveningEnd)
	if err != nil {
		return fmt.Errorf("evening end: %w", err)
	}
	if es >= ee {
		return errors.New("evening start must be before evening end")
	}
	if s.IntervalMinutes < 1 || s.IntervalMinutes > 1440 {
		return errors.New("interval_minutes must be between 1 and 1440")
	}
	return nil
}

// ValidatePlace validates one origin or destination.
func ValidatePlace(p Place) error {
	if strings.TrimSpace(p.PlaceID) == "" {
		return errors.New("place_id is required")
	}
	if strings.TrimSpace(p.Label) == "" {
		return errors.New("label is required")
	}
	if p.Latitude < -90 || p.Latitude > 90 || p.Longitude < -180 || p.Longitude > 180 {
		return fmt.Errorf("invalid coordinates for %q", p.Label)
	}
	return nil
}

// ValidateConfig validates a complete config before saving.
func ValidateConfig(c Config) error {
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("name is required")
	}
	if len(c.Name) > 160 {
		return errors.New("name must be at most 160 characters")
	}
	if err := ValidateSchedule(c.Schedule()); err != nil {
		return err
	}
	if len(c.Origins) == 0 {
		return errors.New("at least one origin is required")
	}
	if len(c.Destinations) == 0 {
		return errors.New("at least one destination is required")
	}
	if len(c.Origins) > 50 || len(c.Destinations) > 50 {
		return errors.New("at most 50 origins and 50 destinations are supported")
	}
	if len(c.Origins)*len(c.Destinations) > 2500 {
		return errors.New("a config may contain at most 2500 origin-destination pairs")
	}
	for i, p := range c.Origins {
		if err := ValidatePlace(p); err != nil {
			return fmt.Errorf("origin %d: %w", i+1, err)
		}
	}
	for i, p := range c.Destinations {
		if err := ValidatePlace(p); err != nil {
			return fmt.Errorf("destination %d: %w", i+1, err)
		}
	}
	return nil
}

// GetSettings returns the global default schedule.
func (s *Store) GetSettings(ctx context.Context) (Schedule, error) {
	var sch Schedule
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT morning_start, morning_end, evening_start, evening_end, interval_minutes, timezone, updated_at FROM settings WHERE id = 1`).
		Scan(&sch.MorningStart, &sch.MorningEnd, &sch.EveningStart, &sch.EveningEnd, &sch.IntervalMinutes, &sch.Timezone, &raw)
	if err != nil {
		return Schedule{}, err
	}
	sch.UpdatedAt = parseTime(raw)
	return sch, nil
}

// UpdateSettings validates and saves the global default schedule.
func (s *Store) UpdateSettings(ctx context.Context, sch Schedule) (Schedule, error) {
	if err := ValidateSchedule(sch); err != nil {
		return Schedule{}, err
	}
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx, `UPDATE settings SET morning_start=?, morning_end=?, evening_start=?, evening_end=?, interval_minutes=?, timezone=?, updated_at=? WHERE id = 1`,
		sch.MorningStart, sch.MorningEnd, sch.EveningStart, sch.EveningEnd, sch.IntervalMinutes, sch.Timezone, formatTime(now))
	if err != nil {
		return Schedule{}, err
	}
	sch.UpdatedAt = now
	return sch, nil
}
