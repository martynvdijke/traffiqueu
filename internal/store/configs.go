package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// GetConfig loads one config with its origins and destinations.
func (s *Store) GetConfig(ctx context.Context, id int64) (Config, error) {
	var c Config
	var enabled int
	var createdAt, updatedAt string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, enabled, timezone, morning_start, morning_end, evening_start, evening_end,
		       interval_minutes, created_at, updated_at
		FROM configs WHERE id = ? AND deleted_at IS NULL`, id).
		Scan(&c.ID, &c.Name, &enabled, &c.Timezone, &c.MorningStart, &c.MorningEnd,
			&c.EveningStart, &c.EveningEnd, &c.IntervalMinutes, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Config{}, ErrNotFound
	}
	if err != nil {
		return Config{}, err
	}
	c.Enabled = enabled == 1
	c.CreatedAt = parseTime(createdAt)
	c.UpdatedAt = parseTime(updatedAt)
	c.Origins = []Place{}
	c.Destinations = []Place{}
	rows, err := s.db.QueryContext(ctx, `
		SELECT cp.kind, p.id, p.google_place_id, p.label, p.latitude, p.longitude
		FROM config_places cp
		JOIN places p ON p.id = cp.place_ref
		WHERE cp.config_id = ?
		ORDER BY cp.kind, cp.position`, id)
	if err != nil {
		return Config{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var p Place
		if err := rows.Scan(&kind, &p.Ref, &p.PlaceID, &p.Label, &p.Latitude, &p.Longitude); err != nil {
			return Config{}, err
		}
		if kind == "origin" {
			c.Origins = append(c.Origins, p)
		} else {
			c.Destinations = append(c.Destinations, p)
		}
	}
	return c, rows.Err()
}

// ListConfigs returns every config ordered by id, with places populated.
func (s *Store) ListConfigs(ctx context.Context) ([]Config, error) {
	configs := []Config{}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, enabled, timezone, morning_start, morning_end, evening_start, evening_end,
		       interval_minutes, created_at, updated_at
		FROM configs WHERE deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	index := map[int64]int{}
	for rows.Next() {
		var c Config
		var enabled int
		var createdAt, updatedAt string
		if err := rows.Scan(&c.ID, &c.Name, &enabled, &c.Timezone, &c.MorningStart, &c.MorningEnd,
			&c.EveningStart, &c.EveningEnd, &c.IntervalMinutes, &createdAt, &updatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		c.Enabled = enabled == 1
		c.CreatedAt = parseTime(createdAt)
		c.UpdatedAt = parseTime(updatedAt)
		c.Origins = []Place{}
		c.Destinations = []Place{}
		index[c.ID] = len(configs)
		configs = append(configs, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	placeRows, err := s.db.QueryContext(ctx, `
		SELECT cp.config_id, cp.kind, p.id, p.google_place_id, p.label, p.latitude, p.longitude
		FROM config_places cp
		JOIN places p ON p.id = cp.place_ref
		ORDER BY cp.config_id, cp.kind, cp.position`)
	if err != nil {
		return nil, err
	}
	defer placeRows.Close()
	for placeRows.Next() {
		var configID int64
		var kind string
		var p Place
		if err := placeRows.Scan(&configID, &kind, &p.Ref, &p.PlaceID, &p.Label, &p.Latitude, &p.Longitude); err != nil {
			return nil, err
		}
		i, ok := index[configID]
		if !ok {
			continue
		}
		if kind == "origin" {
			configs[i].Origins = append(configs[i].Origins, p)
		} else {
			configs[i].Destinations = append(configs[i].Destinations, p)
		}
	}
	return configs, placeRows.Err()
}

func getOrCreatePlaceTx(ctx context.Context, tx *sql.Tx, p Place) (int64, error) {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO places (google_place_id, label, latitude, longitude)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(google_place_id, label, latitude, longitude) DO NOTHING`,
		p.PlaceID, p.Label, p.Latitude, p.Longitude); err != nil {
		return 0, err
	}
	var id int64
	err := tx.QueryRowContext(ctx, `
		SELECT id FROM places
		WHERE google_place_id = ? AND label = ? AND latitude = ? AND longitude = ?`,
		p.PlaceID, p.Label, p.Latitude, p.Longitude).Scan(&id)
	return id, err
}

func writeConfigPlacesTx(ctx context.Context, tx *sql.Tx, configID int64, origins, destinations []Place) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM config_places WHERE config_id = ?`, configID); err != nil {
		return err
	}
	insert := func(kind string, places []Place) error {
		for i, p := range places {
			ref, err := getOrCreatePlaceTx(ctx, tx, p)
			if err != nil {
				return err
			}
			// Keep the caller's config response populated with the canonical ref.
			places[i].Ref = ref
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO config_places (config_id, kind, position, place_ref)
				VALUES (?, ?, ?, ?)`, configID, kind, i, ref); err != nil {
				return err
			}
		}
		return nil
	}
	if err := insert("origin", origins); err != nil {
		return err
	}
	return insert("destination", destinations)
}

// CreateConfig validates and inserts a config. Missing schedule fields are
// expected to have been seeded by the caller (or via SeedConfigSchedule).
func (s *Store) CreateConfig(ctx context.Context, c Config) (Config, error) {
	c.Name = trimSpace(c.Name)
	if err := ValidateConfig(c); err != nil {
		return Config{}, err
	}
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Config{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO configs (name, enabled, timezone, morning_start, morning_end, evening_start, evening_end, interval_minutes, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.Name, boolToInt(c.Enabled), c.Timezone, c.MorningStart, c.MorningEnd, c.EveningStart, c.EveningEnd,
		c.IntervalMinutes, formatTime(now), formatTime(now))
	if err != nil {
		return Config{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Config{}, err
	}
	if err := writeConfigPlacesTx(ctx, tx, id, c.Origins, c.Destinations); err != nil {
		return Config{}, err
	}
	if err := tx.Commit(); err != nil {
		return Config{}, err
	}
	return s.GetConfig(ctx, id)
}

// UpdateConfig validates and updates all config fields and places.
func (s *Store) UpdateConfig(ctx context.Context, c Config) (Config, error) {
	c.Name = trimSpace(c.Name)
	if err := ValidateConfig(c); err != nil {
		return Config{}, err
	}
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Config{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
		UPDATE configs SET name=?, enabled=?, timezone=?, morning_start=?, morning_end=?, evening_start=?, evening_end=?,
		       interval_minutes=?, updated_at=?
		WHERE id = ? AND deleted_at IS NULL`,
		c.Name, boolToInt(c.Enabled), c.Timezone, c.MorningStart, c.MorningEnd, c.EveningStart, c.EveningEnd,
		c.IntervalMinutes, formatTime(now), c.ID)
	if err != nil {
		return Config{}, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return Config{}, ErrNotFound
	}
	if err := writeConfigPlacesTx(ctx, tx, c.ID, c.Origins, c.Destinations); err != nil {
		return Config{}, err
	}
	if err := tx.Commit(); err != nil {
		return Config{}, err
	}
	return s.GetConfig(ctx, c.ID)
}

// DeleteConfig soft-deletes a config so its historical measurements are kept
// indefinitely. Deleted configs are hidden from lists, edits and scheduling.
func (s *Store) DeleteConfig(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE configs SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL`, formatTime(time.Now().UTC()), id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n' || s[start] == '\r') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\n' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}

// SeedConfigSchedule fills any empty schedule fields from the global defaults.
func (s *Store) SeedConfigSchedule(ctx context.Context, c *Config) error {
	defaults, err := s.GetSettings(ctx)
	if err != nil {
		return fmt.Errorf("load settings: %w", err)
	}
	if c.Timezone == "" {
		c.Timezone = defaults.Timezone
	}
	if c.MorningStart == "" {
		c.MorningStart = defaults.MorningStart
	}
	if c.MorningEnd == "" {
		c.MorningEnd = defaults.MorningEnd
	}
	if c.EveningStart == "" {
		c.EveningStart = defaults.EveningStart
	}
	if c.EveningEnd == "" {
		c.EveningEnd = defaults.EveningEnd
	}
	if c.IntervalMinutes == 0 {
		c.IntervalMinutes = defaults.IntervalMinutes
	}
	return nil
}

// SeedConfigSchedule keeps existing values when merging partial updates.
func MergeConfigSchedule(c *Config, timezone, morningStart, morningEnd, eveningStart, eveningEnd string, interval int) {
	if timezone != "" {
		c.Timezone = timezone
	}
	if morningStart != "" {
		c.MorningStart = morningStart
	}
	if morningEnd != "" {
		c.MorningEnd = morningEnd
	}
	if eveningStart != "" {
		c.EveningStart = eveningStart
	}
	if eveningEnd != "" {
		c.EveningEnd = eveningEnd
	}
	if interval != 0 {
		c.IntervalMinutes = interval
	}
}
