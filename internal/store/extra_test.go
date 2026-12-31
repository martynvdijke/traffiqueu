package store

import (
	"context"
	"testing"
	"time"
)

func TestManualRunTriggerAndPairFilteredExports(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	cfg, err := st.CreateConfig(ctx, sampleConfig())
	if err != nil {
		t.Fatal(err)
	}
	o0, o1, d0 := cfg.Origins[0].Ref, cfg.Origins[1].Ref, cfg.Destinations[0].Ref
	slot := time.Date(2026, 1, 5, 6, 0, 0, 0, time.UTC)
	runID, created, err := st.CreateRunIfAbsentWithTrigger(ctx, cfg.ID, "morning", slot, "2026-01-05", slot, "manual")
	if err != nil || !created {
		t.Fatalf("create manual run: id=%d created=%v err=%v", runID, created, err)
	}
	if _, created, err := st.CreateRunIfAbsentWithTrigger(ctx, cfg.ID, "morning", slot, "2026-01-05", slot, "manual"); err != nil || created {
		t.Fatalf("duplicate manual run should be ignored: created=%v err=%v", created, err)
	}
	run, err := st.GetRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Trigger != "manual" {
		t.Fatalf("trigger = %q, want manual", run.Trigger)
	}
	if err := st.FinishRun(ctx, runID, "ok", "", slot, []MeasurementInput{
		{OriginIndex: 0, DestinationIndex: 0, OriginPlaceRef: o0, DestinationRef: d0, DurationSeconds: intPtr(600), DistanceMeters: intPtr(5000), Status: "ok"},
		{OriginIndex: 1, DestinationIndex: 0, OriginPlaceRef: o1, DestinationRef: d0, DurationSeconds: intPtr(900), DistanceMeters: intPtr(8000), Status: "ok"},
	}); err != nil {
		t.Fatal(err)
	}
	// Default scheduled creation still gets trigger=schedule.
	scheduledID, _, err := st.CreateRunIfAbsent(ctx, cfg.ID, "evening", slot.Add(time.Hour), "2026-01-05", slot)
	if err != nil {
		t.Fatal(err)
	}
	scheduled, err := st.GetRun(ctx, scheduledID)
	if err != nil {
		t.Fatal(err)
	}
	if scheduled.Trigger != "schedule" {
		t.Fatalf("scheduled trigger = %q, want schedule", scheduled.Trigger)
	}
	recent, err := st.RecentRuns(ctx, cfg.ID, 10)
	if err != nil || len(recent) != 2 {
		t.Fatalf("recent runs = %+v, %v", recent, err)
	}
	if recent[0].Trigger != "schedule" || recent[1].Trigger != "manual" {
		t.Fatalf("recent triggers = %q, %q", recent[0].Trigger, recent[1].Trigger)
	}

	oi, di := 1, 0
	raw := []RawRow{}
	if err := st.ForEachRawRow(ctx, ExportFilter{ConfigID: cfg.ID, OriginIndex: &oi, DestinationIndex: &di}, func(r RawRow) error {
		raw = append(raw, r)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(raw) != 1 || raw[0].Origin != "Office, Utrecht" || raw[0].DurationSecond == nil || *raw[0].DurationSecond != 900 {
		t.Fatalf("pair raw rows = %+v", raw)
	}
	summaries := []SummaryRow{}
	if err := st.ForEachSummaryRow(ctx, ExportFilter{ConfigID: cfg.ID, OriginIndex: &oi, DestinationIndex: &di}, func(r SummaryRow) error {
		summaries = append(summaries, r)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 || summaries[0].Origin != "Office, Utrecht" || summaries[0].Measurements != 1 || summaries[0].AvgDurationSeconds == nil || *summaries[0].AvgDurationSeconds != 900 {
		t.Fatalf("pair summary rows = %+v", summaries)
	}
}
