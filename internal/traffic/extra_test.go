package traffic

import (
	"context"
	"testing"
	"time"

	"traffiqueu/internal/googleapi"
	"traffiqueu/internal/store"
)

func TestNextSlot(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(
		[]store.Place{{PlaceID: "o", Label: "Home", Latitude: 52.1, Longitude: 4.1}},
		[]store.Place{{PlaceID: "d", Label: "Work", Latitude: 52.2, Longitude: 4.2}},
	)
	at := func(y int, m time.Month, d, h, min int) time.Time {
		return time.Date(y, m, d, h, min, 0, 0, loc)
	}
	cases := []struct {
		name      string
		now       time.Time
		wantDir   string
		wantDate  string
		wantLocal string
	}{
		{"before morning", at(2026, 1, 5, 6, 59), "morning", "2026-01-05", "07:00"},
		{"at slot is strictly future", at(2026, 1, 5, 7, 0), "morning", "2026-01-05", "07:15"},
		{"after last morning", at(2026, 1, 5, 8, 50), "evening", "2026-01-05", "16:00"},
		{"after last evening rolls to next weekday", at(2026, 1, 5, 17, 45), "morning", "2026-01-06", "07:00"},
		{"friday evening rolls to monday", at(2026, 1, 9, 17, 50), "morning", "2026-01-12", "07:00"},
		{"weekend rolls to monday", at(2026, 1, 10, 10, 0), "morning", "2026-01-12", "07:00"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next, err := NextSlot(cfg, tc.now)
			if err != nil {
				t.Fatalf("next slot: %v", err)
			}
			if next == nil {
				t.Fatal("next slot nil")
			}
			if next.Direction != tc.wantDir || next.LocalDate != tc.wantDate {
				t.Fatalf("next = %+v, want %s %s", next, tc.wantDir, tc.wantDate)
			}
			local := next.ScheduledAt.In(loc).Format("15:04")
			if local != tc.wantLocal {
				t.Fatalf("next local time = %s, want %s", local, tc.wantLocal)
			}
		})
	}
	// Winter UTC offset check: 07:00 CET = 06:00 UTC.
	next, _ := NextSlot(cfg, at(2026, 1, 5, 6, 0))
	if next == nil || next.ScheduledAt.UTC().Hour() != 6 {
		t.Fatalf("winter scheduled_at = %+v", next)
	}
}

func TestTriggerRunNowQueuesBothDirectionsAsManual(t *testing.T) {
	ctx := context.Background()
	st := memStore(t)
	cfg := testConfig(
		[]store.Place{{PlaceID: "o", Label: "Home", Latitude: 52.1, Longitude: 4.1}},
		[]store.Place{{PlaceID: "d", Label: "Work", Latitude: 52.2, Longitude: 4.2}},
	)
	cfg.Enabled = false // manual runs also work for paused configs
	created, err := st.CreateConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeRoutes{fn: func(origins, destinations []googleapi.Place, departure time.Time) ([]googleapi.CellResult, error) {
		dur, dist := 420, 3000
		return []googleapi.CellResult{{OriginIndex: 0, DestinationIndex: 0, DurationSeconds: &dur, DistanceMeters: &dist, Status: "ok"}}, nil
	}}
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	svc := NewService(st, fake, func() time.Time { return now })
	svc.Logf = func(string, ...any) {}
	runs, err := svc.TriggerRunNow(ctx, created)
	if err != nil {
		t.Fatalf("trigger run now: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs len = %d, want 2", len(runs))
	}
	directions := map[string]bool{}
	for _, r := range runs {
		directions[r.Direction] = true
		if r.Trigger != "manual" {
			t.Fatalf("run trigger = %q, want manual", r.Trigger)
		}
		if r.Status != "running" {
			t.Fatalf("queued run status = %q, want running", r.Status)
		}
	}
	if !directions["morning"] || !directions["evening"] {
		t.Fatalf("directions = %+v", directions)
	}
	svc.Wait()
	recent, err := st.RecentRuns(ctx, created.ID, 10)
	if err != nil || len(recent) != 2 {
		t.Fatalf("recent runs = %+v, %v", recent, err)
	}
	for _, r := range recent {
		if r.Trigger != "manual" || r.Status != "ok" {
			t.Fatalf("completed manual run = %+v", r)
		}
	}
	var measurements int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM measurements WHERE run_id IN (?, ?)`, runs[0].ID, runs[1].ID).Scan(&measurements); err != nil || measurements != 2 {
		t.Fatalf("measurements = %d, err=%v", measurements, err)
	}
}
