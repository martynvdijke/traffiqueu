package traffic

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"traffiqueu/internal/googleapi"
	"traffiqueu/internal/store"
)

type fakeRoutes struct {
	mu      sync.Mutex
	calls   int
	origins [][]string
	dests   [][]string
	depart  []time.Time
	fn      func(origins, destinations []googleapi.Place, departure time.Time) ([]googleapi.CellResult, error)
}

func (f *fakeRoutes) ComputeRouteMatrix(ctx context.Context, origins, destinations []googleapi.Place, departure time.Time) ([]googleapi.CellResult, error) {
	f.mu.Lock()
	f.calls++
	ol := make([]string, len(origins))
	for i, p := range origins {
		ol[i] = p.Label
	}
	dl := make([]string, len(destinations))
	for i, p := range destinations {
		dl[i] = p.Label
	}
	f.origins = append(f.origins, ol)
	f.dests = append(f.dests, dl)
	f.depart = append(f.depart, departure)
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(origins, destinations, departure)
	}
	return nil, nil
}

func memStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func testConfig(origins, dests []store.Place) store.Config {
	return store.Config{
		Name:            "Test",
		Enabled:         true,
		Timezone:        "Europe/Amsterdam",
		MorningStart:    "07:00",
		MorningEnd:      "09:00",
		EveningStart:    "16:00",
		EveningEnd:      "18:00",
		IntervalMinutes: 15,
		Origins:         origins,
		Destinations:    dests,
	}
}

func TestDueSlotsWindowEdgesWeekdaysAndTimezone(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(nil, nil)
	monday := func(h, m int) time.Time { return time.Date(2026, 1, 5, h, m, 0, 0, loc) }

	for _, tc := range []struct {
		name   string
		at     time.Time
		expect string
	}{
		{"morning start inclusive", monday(7, 0), "morning"},
		{"morning interval", monday(7, 15), "morning"},
		{"morning end-1 interval", monday(8, 45), "morning"},
		{"morning end exclusive", monday(9, 0), ""},
		{"morning non-slot minute", monday(7, 1), ""},
		{"evening start inclusive", monday(16, 0), "evening"},
		{"evening end-1 interval", monday(17, 45), "evening"},
		{"evening end exclusive", monday(18, 0), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slots, err := DueSlots(cfg, tc.at)
			if err != nil {
				t.Fatalf("due slots: %v", err)
			}
			if tc.expect == "" {
				if len(slots) != 0 {
					t.Fatalf("slots = %+v, want none", slots)
				}
				return
			}
			if len(slots) != 1 || slots[0].Direction != tc.expect || slots[0].LocalDate != "2026-01-05" {
				t.Fatalf("slots = %+v, want one %s", slots, tc.expect)
			}
		})
	}
	slots, _ := DueSlots(cfg, monday(7, 0))
	if len(slots) != 1 || slots[0].ScheduledAt.UTC().Hour() != 6 {
		t.Fatalf("winter UTC time = %v, want 06:00Z", slots)
	}
	// Summer: local 07:00 CEST is 05:00 UTC.
	summer := time.Date(2026, 7, 6, 7, 0, 0, 0, loc)
	slots, _ = DueSlots(cfg, summer)
	if len(slots) != 1 || slots[0].ScheduledAt.UTC().Hour() != 5 {
		t.Fatalf("summer UTC time = %+v, want 05:00Z", slots)
	}
	// A UTC instant that is 07:00 local winter must be due.
	utcNow := time.Date(2026, 1, 5, 6, 0, 0, 0, time.UTC)
	slots, _ = DueSlots(cfg, utcNow)
	if len(slots) != 1 || slots[0].Direction != "morning" {
		t.Fatalf("UTC input slots = %+v", slots)
	}
	// Weekend produces nothing.
	for _, day := range []int{10, 11} {
		weekend := time.Date(2026, 1, day, 7, 0, 0, 0, loc)
		if slots, _ := DueSlots(cfg, weekend); len(slots) != 0 {
			t.Fatalf("weekend day %d slots = %+v", day, slots)
		}
	}
	// Non-midnight-aligned schedule starts at its own start.
	custom := cfg
	custom.MorningStart = "07:10"
	custom.MorningEnd = "08:00"
	custom.IntervalMinutes = 20
	for _, tc := range []struct {
		min  int
		want bool
	}{{420, false}, {430, true}, {450, true}, {470, true}, {480, false}, {475, false}} {
		slots, err := DueSlots(custom, time.Date(2026, 1, 5, tc.min/60, tc.min%60, 0, 0, loc))
		if err != nil {
			t.Fatal(err)
		}
		if (len(slots) == 1) != tc.want {
			t.Fatalf("minute %d slots = %+v, want due=%v", tc.min, slots, tc.want)
		}
	}
}

func TestScheduleDueNoBackfillAndDedupe(t *testing.T) {
	ctx := context.Background()
	st := memStore(t)
	cfg := testConfig(
		[]store.Place{{PlaceID: "o", Label: "Home", Latitude: 52.1, Longitude: 4.1}},
		[]store.Place{{PlaceID: "d", Label: "Work", Latitude: 52.2, Longitude: 4.2}},
	)
	created, err := st.CreateConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeRoutes{fn: func(origins, destinations []googleapi.Place, departure time.Time) ([]googleapi.CellResult, error) {
		dur, dist := 600, 5000
		return []googleapi.CellResult{{OriginIndex: 0, DestinationIndex: 0, DurationSeconds: &dur, DistanceMeters: &dist, Status: "ok"}}, nil
	}}
	now := time.Date(2026, 1, 5, 7, 0, 30, 0, time.FixedZone("CET", 3600))
	svc := NewService(st, fake, func() time.Time { return now })
	svc.Logf = func(string, ...any) {}

	// 07:01 is not a slot: no catch-up/backfill.
	_, _ = time.LoadLocation("Europe/Amsterdam")
	late := time.Date(2026, 1, 5, 7, 1, 0, 0, time.FixedZone("CET", 3600))
	if ids, err := svc.ScheduleDue(ctx, late); err != nil || len(ids) != 0 {
		t.Fatalf("late schedule = %v, %v; want none", ids, err)
	}
	ids, err := svc.ScheduleDue(ctx, now)
	if err != nil || len(ids) != 1 {
		t.Fatalf("due schedule = %v, %v; want one", ids, err)
	}
	svc.Wait()
	// Second tick in the same slot minute must not duplicate.
	if ids, err := svc.ScheduleDue(ctx, now); err != nil || len(ids) != 0 {
		t.Fatalf("dup schedule = %v, %v; want none", ids, err)
	}
	var runs int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM runs WHERE config_id = ?`, created.ID).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Fatalf("runs = %d, want 1", runs)
	}
	var status string
	var duration *int
	if err := st.DB().QueryRow(`SELECT r.status, m.duration_seconds FROM runs r JOIN measurements m ON m.run_id = r.id WHERE r.config_id = ?`, created.ID).Scan(&status, &duration); err != nil {
		t.Fatal(err)
	}
	if status != "ok" || duration == nil || *duration != 600 {
		t.Fatalf("run status=%s duration=%v", status, duration)
	}
}

func TestExecuteRunMorningAndEveningDirectionMapping(t *testing.T) {
	ctx := context.Background()
	st := memStore(t)
	cfg := testConfig(
		[]store.Place{
			{PlaceID: "o1", Label: "Home A", Latitude: 52.1, Longitude: 4.1},
			{PlaceID: "o2", Label: "Home B", Latitude: 52.2, Longitude: 4.2},
		},
		[]store.Place{
			{PlaceID: "d1", Label: "Work X", Latitude: 52.3, Longitude: 4.3},
			{PlaceID: "d2", Label: "Work Y", Latitude: 52.4, Longitude: 4.4},
		},
	)
	created, err := st.CreateConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeRoutes{fn: func(origins, destinations []googleapi.Place, departure time.Time) ([]googleapi.CellResult, error) {
		var out []googleapi.CellResult
		for oi := range origins {
			for di := range destinations {
				dur := 100 + oi*10 + di
				dist := 1000 + oi*100 + di*10
				out = append(out, googleapi.CellResult{OriginIndex: oi, DestinationIndex: di, DurationSeconds: &dur, DistanceMeters: &dist, Status: "ok"})
			}
		}
		return out, nil
	}}
	now := time.Date(2026, 1, 5, 7, 0, 0, 0, time.FixedZone("CET", 3600))
	svc := NewService(st, fake, func() time.Time { return now })
	svc.Logf = func(string, ...any) {}

	morningSlot := time.Date(2026, 1, 5, 6, 0, 0, 0, time.UTC)
	morningID, _, err := st.CreateRunIfAbsent(ctx, created.ID, "morning", morningSlot, "2026-01-05", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ExecuteRun(ctx, morningID); err != nil {
		t.Fatalf("morning run: %v", err)
	}
	if len(fake.origins) != 1 || strings.Join(fake.origins[0], ",") != "Home A,Home B" || strings.Join(fake.dests[0], ",") != "Work X,Work Y" {
		t.Fatalf("morning travel lists = %v -> %v", fake.origins, fake.dests)
	}
	if !fake.depart[0].Equal(morningSlot) {
		t.Fatalf("departure = %v, want %v", fake.depart[0], morningSlot)
	}

	eveningSlot := time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC)
	eveningID, _, err := st.CreateRunIfAbsent(ctx, created.ID, "evening", eveningSlot, "2026-01-05", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ExecuteRun(ctx, eveningID); err != nil {
		t.Fatalf("evening run: %v", err)
	}
	if len(fake.origins) != 2 || strings.Join(fake.origins[1], ",") != "Work X,Work Y" || strings.Join(fake.dests[1], ",") != "Home A,Home B" {
		t.Fatalf("evening travel lists = %v -> %v", fake.origins, fake.dests)
	}

	// Canonical pair (1,1) in the evening must travel from destination[1] to origin[1].
	var originRef, destRef int64
	if err := st.DB().QueryRow(`
		SELECT origin_place_ref, destination_place_ref FROM measurements
		WHERE run_id = ? AND origin_index = 1 AND destination_index = 1`, eveningID).Scan(&originRef, &destRef); err != nil {
		t.Fatal(err)
	}
	if originRef != created.Destinations[1].Ref || destRef != created.Origins[1].Ref {
		t.Fatalf("evening refs = (%d,%d), want destRef=%d -> originRef=%d", originRef, destRef, created.Destinations[1].Ref, created.Origins[1].Ref)
	}
	var morningOriginRef, morningDestRef int64
	if err := st.DB().QueryRow(`
		SELECT origin_place_ref, destination_place_ref FROM measurements
		WHERE run_id = ? AND origin_index = 1 AND destination_index = 1`, morningID).Scan(&morningOriginRef, &morningDestRef); err != nil {
		t.Fatal(err)
	}
	if morningOriginRef != created.Origins[1].Ref || morningDestRef != created.Destinations[1].Ref {
		t.Fatalf("morning refs = (%d,%d), want originRef=%d -> destRef=%d", morningOriginRef, morningDestRef, created.Origins[1].Ref, created.Destinations[1].Ref)
	}
	// Evening duration formula still uses travel matrix indices: Work X/Y as origins.
	var duration *int
	if err := st.DB().QueryRow(`SELECT duration_seconds FROM measurements WHERE run_id = ? AND origin_index = 1 AND destination_index = 1`, eveningID).Scan(&duration); err != nil {
		t.Fatal(err)
	}
	// travel origin index is destination index 1, travel destination index is origin index 1 => 100+10+1=111.
	if duration == nil || *duration != 111 {
		t.Fatalf("evening duration = %v, want 111", duration)
	}
}

func TestExecuteRunFailuresNeverFabricateDurations(t *testing.T) {
	ctx := context.Background()
	st := memStore(t)
	cfg := testConfig(
		[]store.Place{{PlaceID: "o", Label: "Home", Latitude: 52.1, Longitude: 4.1}},
		[]store.Place{
			{PlaceID: "d1", Label: "Work 1", Latitude: 52.2, Longitude: 4.2},
			{PlaceID: "d2", Label: "Work 2", Latitude: 52.3, Longitude: 4.3},
		},
	)
	created, err := st.CreateConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 5, 7, 0, 0, 0, time.UTC)
	svc := NewService(st, &fakeRoutes{fn: func(origins, destinations []googleapi.Place, departure time.Time) ([]googleapi.CellResult, error) {
		dur := 300
		return []googleapi.CellResult{
			{OriginIndex: 0, DestinationIndex: 0, DurationSeconds: &dur, Status: "ok"},
			{OriginIndex: 0, DestinationIndex: 1, Status: "failed", Error: "no route"},
		}, nil
	}}, func() time.Time { return now })
	svc.Logf = func(string, ...any) {}

	runID, _, _ := st.CreateRunIfAbsent(ctx, created.ID, "morning", now, "2026-01-05", now)
	if err := svc.ExecuteRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	var status, errMsg string
	if err := st.DB().QueryRow(`SELECT status, error FROM runs WHERE id = ?`, runID).Scan(&status, &errMsg); err != nil {
		t.Fatal(err)
	}
	if status != "partial" || !strings.Contains(errMsg, "no route") {
		t.Fatalf("partial run status=%s error=%q", status, errMsg)
	}
	var okDur, failedDur *int
	var failedStatus, failedErr string
	if err := st.DB().QueryRow(`SELECT duration_seconds FROM measurements WHERE run_id = ? AND destination_index = 0`, runID).Scan(&okDur); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow(`SELECT duration_seconds, status, error FROM measurements WHERE run_id = ? AND destination_index = 1`, runID).Scan(&failedDur, &failedStatus, &failedErr); err != nil {
		t.Fatal(err)
	}
	if okDur == nil || *okDur != 300 {
		t.Fatalf("ok duration = %v", okDur)
	}
	if failedDur != nil || failedStatus != "failed" || failedErr != "no route" {
		t.Fatalf("failed cell duration=%v status=%s error=%q", failedDur, failedStatus, failedErr)
	}

	// Whole-call failure must mark every cell failed with no durations.
	cfg2 := testConfig(
		[]store.Place{{PlaceID: "o", Label: "Home", Latitude: 52.1, Longitude: 4.1}},
		[]store.Place{{PlaceID: "d", Label: "Work", Latitude: 52.2, Longitude: 4.2}},
	)
	cfg2.Name = "Fail"
	created2, err := st.CreateConfig(ctx, cfg2)
	if err != nil {
		t.Fatal(err)
	}
	failSvc := NewService(st, &fakeRoutes{fn: func(origins, destinations []googleapi.Place, departure time.Time) ([]googleapi.CellResult, error) {
		return nil, errors.New("upstream down")
	}}, func() time.Time { return now })
	failSvc.Logf = func(string, ...any) {}
	failID, _, _ := st.CreateRunIfAbsent(ctx, created2.ID, "morning", now, "2026-01-05", now)
	if err := failSvc.ExecuteRun(ctx, failID); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow(`SELECT status, error FROM runs WHERE id = ?`, failID).Scan(&status, &errMsg); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || !strings.Contains(errMsg, "upstream down") {
		t.Fatalf("failed run status=%s error=%q", status, errMsg)
	}
	var count int
	var durations int
	if err := st.DB().QueryRow(`SELECT COUNT(*), COUNT(duration_seconds) FROM measurements WHERE run_id = ?`, failID).Scan(&count, &durations); err != nil {
		t.Fatal(err)
	}
	if count != 1 || durations != 0 {
		t.Fatalf("failed run cells=%d nonzero durations=%d", count, durations)
	}
}
