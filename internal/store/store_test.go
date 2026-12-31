package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func intPtr(v int) *int { return &v }

func sampleConfig() Config {
	return Config{
		Name:            "Commute",
		Enabled:         true,
		Timezone:        "Europe/Amsterdam",
		MorningStart:    "07:00",
		MorningEnd:      "09:00",
		EveningStart:    "16:00",
		EveningEnd:      "18:00",
		IntervalMinutes: 15,
		Origins: []Place{
			{PlaceID: "origin-home", Label: "Home, Amsterdam", Latitude: 52.37, Longitude: 4.89},
			{PlaceID: "origin-office", Label: "Office, Utrecht", Latitude: 52.09, Longitude: 5.12},
		},
		Destinations: []Place{
			{PlaceID: "dest-school", Label: "School, Haarlem", Latitude: 52.38, Longitude: 4.63},
		},
	}
}

func TestSettingsDefaultsAndValidation(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	sch, err := st.GetSettings(ctx)
	if err != nil {
		t.Fatalf("get settings: %v", err)
	}
	if sch.MorningStart != "07:00" || sch.MorningEnd != "09:00" ||
		sch.EveningStart != "16:00" || sch.EveningEnd != "18:00" ||
		sch.IntervalMinutes != 15 || sch.Timezone != "Europe/Amsterdam" {
		t.Fatalf("unexpected defaults: %+v", sch)
	}

	sch.IntervalMinutes = 20
	sch.MorningStart = "06:30"
	updated, err := st.UpdateSettings(ctx, sch)
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if updated.IntervalMinutes != 20 || updated.MorningStart != "06:30" {
		t.Fatalf("update not reflected: %+v", updated)
	}

	bad := updated
	bad.MorningStart = "10:00"
	if _, err := st.UpdateSettings(ctx, bad); err == nil {
		t.Fatal("expected start after end validation error")
	}
	bad = updated
	bad.Timezone = "Not/AZone"
	if _, err := st.UpdateSettings(ctx, bad); err == nil {
		t.Fatal("expected timezone validation error")
	}
	bad = updated
	bad.IntervalMinutes = 0
	if _, err := st.UpdateSettings(ctx, bad); err == nil {
		t.Fatal("expected interval validation error")
	}
}

func TestConfigCRUDAndPlaceDedup(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	cfg := sampleConfig()
	created, err := st.CreateConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("create config: %v", err)
	}
	if created.ID == 0 || len(created.Origins) != 2 || len(created.Destinations) != 1 {
		t.Fatalf("unexpected created config: %+v", created)
	}
	if created.Origins[0].Ref == 0 || created.Destinations[0].Ref == 0 {
		t.Fatalf("place refs not populated: %+v", created)
	}

	// Creating a second config reusing the same place fields deduplicates places.
	cfg2 := sampleConfig()
	cfg2.Name = "Second"
	cfg2.Destinations = []Place{{PlaceID: "origin-home", Label: "Home, Amsterdam", Latitude: 52.37, Longitude: 4.89}}
	if _, err := st.CreateConfig(ctx, cfg2); err != nil {
		t.Fatalf("create second config: %v", err)
	}
	var places int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM places`).Scan(&places); err != nil {
		t.Fatalf("count places: %v", err)
	}
	if places != 3 {
		t.Fatalf("places count = %d, want 3 unique rows", places)
	}

	list, err := st.ListConfigs(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("list configs = %v, %v", list, err)
	}
	if len(list[0].Origins) != 2 || len(list[1].Destinations) != 1 {
		t.Fatalf("listed places incomplete: %+v", list)
	}

	created.Name = "Updated"
	created.Origins = []Place{{PlaceID: "origin-new", Label: "New home", Latitude: 51.9, Longitude: 4.5}}
	updated, err := st.UpdateConfig(ctx, created)
	if err != nil {
		t.Fatalf("update config: %v", err)
	}
	if updated.Name != "Updated" || len(updated.Origins) != 1 || updated.Origins[0].Label != "New home" {
		t.Fatalf("unexpected update: %+v", updated)
	}

	if err := st.DeleteConfig(ctx, created.ID); err != nil {
		t.Fatalf("delete config: %v", err)
	}
	if _, err := st.GetConfig(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get deleted config err = %v, want ErrNotFound", err)
	}
	if err := st.DeleteConfig(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing config err = %v, want ErrNotFound", err)
	}
}

func TestValidateConfig(t *testing.T) {
	cfg := sampleConfig()
	if err := ValidateConfig(cfg); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cases := []struct {
		name string
		edit func(*Config)
	}{
		{"empty name", func(c *Config) { c.Name = " " }},
		{"no origins", func(c *Config) { c.Origins = nil }},
		{"no destinations", func(c *Config) { c.Destinations = nil }},
		{"bad timezone", func(c *Config) { c.Timezone = "Mars/Olympus" }},
		{"bad interval", func(c *Config) { c.IntervalMinutes = 0 }},
		{"bad place id", func(c *Config) { c.Origins[0].PlaceID = "" }},
		{"bad label", func(c *Config) { c.Destinations[0].Label = "" }},
		{"bad coords", func(c *Config) { c.Origins[0].Latitude = 95 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := cfg
			c.Origins = append([]Place(nil), cfg.Origins...)
			c.Destinations = append([]Place(nil), cfg.Destinations...)
			tc.edit(&c)
			if err := ValidateConfig(c); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestRunsMeasurementsAndDashboard(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	cfg, err := st.CreateConfig(ctx, sampleConfig())
	if err != nil {
		t.Fatalf("create config: %v", err)
	}
	origin0 := cfg.Origins[0].Ref
	origin1 := cfg.Origins[1].Ref
	dest0 := cfg.Destinations[0].Ref

	slotMorning := time.Date(2026, 1, 5, 6, 0, 0, 0, time.UTC) // 07:00 Amsterdam winter
	runID, created, err := st.CreateRunIfAbsent(ctx, cfg.ID, "morning", slotMorning, "2026-01-05", slotMorning)
	if err != nil || !created || runID == 0 {
		t.Fatalf("create run = %d, %v, %v", runID, created, err)
	}
	if _, created, err := st.CreateRunIfAbsent(ctx, cfg.ID, "morning", slotMorning, "2026-01-05", slotMorning); err != nil || created {
		t.Fatalf("duplicate run created=%v err=%v", created, err)
	}
	if err := st.StartRun(ctx, runID, slotMorning); err != nil {
		t.Fatalf("start run: %v", err)
	}
	cells := []MeasurementInput{
		{OriginIndex: 0, DestinationIndex: 0, OriginPlaceRef: origin0, DestinationRef: dest0, DurationSeconds: intPtr(600), DistanceMeters: intPtr(5000), Status: "ok"},
		{OriginIndex: 1, DestinationIndex: 0, OriginPlaceRef: origin1, DestinationRef: dest0, DurationSeconds: intPtr(900), DistanceMeters: intPtr(8000), Status: "ok"},
	}
	if err := st.FinishRun(ctx, runID, "ok", "", slotMorning.Add(time.Minute), cells); err != nil {
		t.Fatalf("finish run: %v", err)
	}

	// Evening run with one okay and one failed cell; a duration on a failed row
	// must never be persisted.
	slotEvening := time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC) // 16:00 Amsterdam
	eveningID, _, err := st.CreateRunIfAbsent(ctx, cfg.ID, "evening", slotEvening, "2026-01-05", slotEvening)
	if err != nil {
		t.Fatalf("create evening run: %v", err)
	}
	eveningCells := []MeasurementInput{
		// evening travel origin is the destination place ref
		{OriginIndex: 0, DestinationIndex: 0, OriginPlaceRef: dest0, DestinationRef: origin0, DurationSeconds: intPtr(700), DistanceMeters: intPtr(5100), Status: "ok"},
		{OriginIndex: 1, DestinationIndex: 0, OriginPlaceRef: dest0, DestinationRef: origin1, DurationSeconds: intPtr(999), DistanceMeters: intPtr(9999), Status: "failed", Error: "no route"},
	}
	if err := st.FinishRun(ctx, eveningID, "partial", "1 of 2 cells failed: no route", slotEvening.Add(time.Minute), eveningCells); err != nil {
		t.Fatalf("finish evening run: %v", err)
	}
	var failedDuration *int64
	if err := st.DB().QueryRow(`SELECT duration_seconds FROM measurements WHERE run_id = ? AND origin_index = 1`, eveningID).Scan(&failedDuration); err != nil {
		t.Fatalf("query failed cell: %v", err)
	}
	if failedDuration != nil {
		t.Fatalf("failed cell duration = %d, want NULL", *failedDuration)
	}

	data, err := st.GetDashboard(ctx, cfg, "2026-01-05", "2026-01-05")
	if err != nil {
		t.Fatalf("dashboard: %v", err)
	}
	if data.Summary.TotalMeasurements != 4 || data.Summary.OKMeasurements != 3 || data.Summary.FailedMeasurements != 1 {
		t.Fatalf("summary counts = %+v", data.Summary)
	}
	if data.Summary.AvgMorningSeconds == nil || *data.Summary.AvgMorningSeconds != 750 {
		t.Fatalf("avg morning = %v, want 750", data.Summary.AvgMorningSeconds)
	}
	if data.Summary.AvgEveningSeconds == nil || *data.Summary.AvgEveningSeconds != 700 {
		t.Fatalf("avg evening = %v, want 700", data.Summary.AvgEveningSeconds)
	}
	if len(data.Series) != 2 {
		t.Fatalf("series len = %d, want 2: %+v", len(data.Series), data.Series)
	}
	if len(data.Pairs) != 2 {
		t.Fatalf("pairs len = %d, want 2: %+v", len(data.Pairs), data.Pairs)
	}
	if data.Pairs[0].OriginLabel != "Home, Amsterdam" || data.Pairs[0].DestinationLabel != "School, Haarlem" {
		t.Fatalf("pair labels = %+v", data.Pairs[0])
	}
	if data.Pairs[0].Morning.OKCount != 1 || data.Pairs[0].Evening.OKCount != 1 || data.Pairs[0].Evening.FailedCount != 0 {
		t.Fatalf("pair 0 counts wrong: %+v", data.Pairs[0])
	}
	if data.Pairs[1].Evening.FailedCount != 1 || data.Pairs[1].Evening.AvgDurationSeconds != nil {
		t.Fatalf("pair 1 evening should be failed with nil avg: %+v", data.Pairs[1])
	}
	if len(data.RecentRuns) != 2 || data.RecentRuns[0].Status != "partial" {
		t.Fatalf("recent runs = %+v", data.RecentRuns)
	}

	// Raw export rows and summary rows.
	var raw []RawRow
	if err := st.ForEachRawRow(ctx, ExportFilter{ConfigID: cfg.ID, Direction: "morning"}, func(r RawRow) error {
		raw = append(raw, r)
		return nil
	}); err != nil {
		t.Fatalf("raw rows: %v", err)
	}
	if len(raw) != 2 || raw[0].DurationSecond == nil || *raw[0].DurationSecond != 600 {
		t.Fatalf("raw rows = %+v", raw)
	}
	var filtered []RawRow
	if err := st.ForEachRawRow(ctx, ExportFilter{ConfigID: cfg.ID, Status: "failed"}, func(r RawRow) error {
		filtered = append(filtered, r)
		return nil
	}); err != nil {
		t.Fatalf("filtered raw rows: %v", err)
	}
	if len(filtered) != 1 || filtered[0].Error != "no route" || filtered[0].DurationSecond != nil {
		t.Fatalf("failed filter rows = %+v", filtered)
	}
	var summaries []SummaryRow
	if err := st.ForEachSummaryRow(ctx, ExportFilter{ConfigID: cfg.ID, Direction: "evening"}, func(r SummaryRow) error {
		summaries = append(summaries, r)
		return nil
	}); err != nil {
		t.Fatalf("summary rows: %v", err)
	}
	if len(summaries) != 2 {
		t.Fatalf("summary rows len = %d: %+v", len(summaries), summaries)
	}
	for _, s := range summaries {
		if s.OKCount == 0 && s.AvgDurationSeconds != nil {
			t.Fatalf("failed summary should not have avg duration: %+v", s)
		}
	}

	// Deleting a config soft-deletes it; historical measurements remain stored.
	if err := st.DeleteConfig(ctx, cfg.ID); err != nil {
		t.Fatalf("delete config: %v", err)
	}
	if _, err := st.GetConfig(ctx, cfg.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted config still visible: %v", err)
	}
	var stored int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM measurements WHERE run_id IN (?, ?)`, runID, eveningID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 4 {
		t.Fatalf("measurements after soft delete = %d, want 4", stored)
	}
}

func TestSessions(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	expiry := time.Now().Add(time.Hour)
	user := SessionUser{Subject: "issuer|sub", Email: "a@example.com", Name: "Alice", Username: "alice"}
	if err := st.PutSession(ctx, "sid", expiry, user); err != nil {
		t.Fatalf("put session: %v", err)
	}
	got, gotExpiry, ok, err := st.GetSession(ctx, "sid")
	if err != nil || !ok || got.Name != "Alice" || gotExpiry.Unix() != expiry.Unix() {
		t.Fatalf("get session = %+v, %v, %v, %v", got, gotExpiry, ok, err)
	}
	if err := st.DeleteSession(ctx, "sid"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, _, ok, _ := st.GetSession(ctx, "sid"); ok {
		t.Fatal("session still present after delete")
	}
	if err := st.PutSession(ctx, "expired", time.Now().Add(-time.Minute), user); err != nil {
		t.Fatalf("put expired: %v", err)
	}
	if _, _, ok, _ := st.GetSession(ctx, "expired"); ok {
		t.Fatal("expired session accepted")
	}
}
