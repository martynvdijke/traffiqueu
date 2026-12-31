package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"traffiqueu/internal/googleapi"
	"traffiqueu/internal/store"
)

type stubPlaces struct {
	suggestions   []googleapi.PlaceSuggestion
	place         googleapi.Place
	autocompleteE error
	detailsE      error
	lastQuery     string
	lastPlaceID   string
}

func (s *stubPlaces) Autocomplete(_ context.Context, q string) ([]googleapi.PlaceSuggestion, error) {
	s.lastQuery = q
	if s.autocompleteE != nil {
		return nil, s.autocompleteE
	}
	return s.suggestions, nil
}

func (s *stubPlaces) Details(_ context.Context, id string) (googleapi.Place, error) {
	s.lastPlaceID = id
	if s.detailsE != nil {
		return googleapi.Place{}, s.detailsE
	}
	return s.place, nil
}

type stubRoutes struct{}

func (s *stubRoutes) ComputeRouteMatrix(context.Context, []googleapi.Place, []googleapi.Place, time.Time) ([]googleapi.CellResult, error) {
	return nil, errors.New("not used")
}

func testClock() time.Time {
	return time.Now().UTC().Truncate(time.Second)
}

func newTestApp(t *testing.T, oidc OIDCConfig, places googleapi.PlacesClient) (*App, *store.Store) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if places == nil {
		places = &stubPlaces{}
	}
	app, err := NewApp(AppConfig{
		Store:         st,
		OIDC:          oidc,
		SecureCookies: false,
		SessionTTL:    time.Hour,
		RoutesClient:  &stubRoutes{},
		PlacesClient:  places,
		Version:       "test",
		Now:           testClock,
	})
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	t.Cleanup(func() { app.traffic.Wait() })
	if oidc.Enabled {
		// The OIDC flow itself is covered by dedicated tests; redirect URL is
		// predictable for these session tests.
		app.publicBaseURL = "https://traffiqueu.example.com"
	}
	return app, st
}

func request(t *testing.T, app *App, method, target, body string, headers map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	w := httptest.NewRecorder()
	app.Handler().ServeHTTP(w, req)
	return w
}

func decodeJSONBody(t *testing.T, w *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), dst); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
}

const testConfigBody = `{
	"name":"Commute",
	"origins":[{"place_id":"home","label":"Home","latitude":52.37,"longitude":4.89}],
	"destinations":[{"place_id":"work","label":"Work","latitude":52.09,"longitude":5.12}]
}`

func TestLocalModePagesAndAPI(t *testing.T) {
	app, _ := newTestApp(t, OIDCConfig{Enabled: false}, nil)

	for _, tc := range []struct {
		path   string
		status int
		html   bool
	}{
		{"/", 200, true},
		{"/configs", 200, true},
		{"/configs/new", 200, true},
		{"/settings", 200, true},
		{"/login", 200, true},
		{"/configs/999/edit", 404, true},
		{"/nope", 404, true},
		{"/healthz", 200, false},
	} {
		w := request(t, app, http.MethodGet, tc.path, "", nil)
		if w.Code != tc.status {
			t.Fatalf("GET %s = %d %s, want %d", tc.path, w.Code, w.Body.String(), tc.status)
		}
		if tc.html && !strings.Contains(w.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("GET %s content-type = %q", tc.path, w.Header().Get("Content-Type"))
		}
	}
	w := request(t, app, http.MethodGet, "/api/me", "", nil)
	if w.Code != 200 {
		t.Fatalf("me = %d %s", w.Code, w.Body.String())
	}
	var me struct {
		Authenticated bool `json:"authenticated"`
		OIDCEnabled   bool `json:"oidc_enabled"`
		User          struct {
			Username string `json:"username"`
		} `json:"user"`
	}
	decodeJSONBody(t, w, &me)
	if !me.Authenticated || me.OIDCEnabled || me.User.Username != "local" {
		t.Fatalf("me = %+v", me)
	}
	w = request(t, app, http.MethodGet, "/api/does-not-exist", "", nil)
	if w.Code != 404 || !strings.Contains(w.Body.String(), "not found") {
		t.Fatalf("api 404 = %d %s", w.Code, w.Body.String())
	}
}

func TestConfigCRUDAndSettingsSeeding(t *testing.T) {
	app, _ := newTestApp(t, OIDCConfig{Enabled: false}, nil)
	ctx := context.Background()

	// Create seeds missing schedule fields from defaults.
	w := request(t, app, http.MethodPost, "/api/configs", testConfigBody, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	var cfg store.Config
	decodeJSONBody(t, w, &cfg)
	if cfg.ID == 0 || !cfg.Enabled || cfg.Timezone != "Europe/Amsterdam" ||
		cfg.MorningStart != "07:00" || cfg.MorningEnd != "09:00" ||
		cfg.EveningStart != "16:00" || cfg.EveningEnd != "18:00" || cfg.IntervalMinutes != 15 {
		t.Fatalf("created config = %+v", cfg)
	}
	if len(cfg.Origins) != 1 || cfg.Origins[0].PlaceID != "home" || cfg.Destinations[0].Label != "Work" {
		t.Fatalf("created places = %+v / %+v", cfg.Origins, cfg.Destinations)
	}

	// Validation failures.
	for name, body := range map[string]string{
		"missing name":        `{"origins":[{"place_id":"o","label":"O","latitude":1,"longitude":2}],"destinations":[{"place_id":"d","label":"D","latitude":1,"longitude":2}]}`,
		"missing origins":     `{"name":"X","destinations":[{"place_id":"d","label":"D","latitude":1,"longitude":2}]}`,
		"bad interval":        `{"name":"X","interval_minutes":0,"origins":[{"place_id":"o","label":"O","latitude":1,"longitude":2}],"destinations":[{"place_id":"d","label":"D","latitude":1,"longitude":2}]}`,
		"bad time order":      `{"name":"X","morning_start":"09:00","morning_end":"07:00","origins":[{"place_id":"o","label":"O","latitude":1,"longitude":2}],"destinations":[{"place_id":"d","label":"D","latitude":1,"longitude":2}]}`,
		"bad JSON":            `{`,
		"missing destination": `{"name":"X","origins":[{"place_id":"o","label":"O","latitude":1,"longitude":2}]}`,
	} {
		w := request(t, app, http.MethodPost, "/api/configs", body, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d %s, want 400", name, w.Code, w.Body.String())
		}
	}

	// List / get.
	w = request(t, app, http.MethodGet, "/api/configs", "", nil)
	var list struct {
		Configs []store.Config `json:"configs"`
	}
	decodeJSONBody(t, w, &list)
	if len(list.Configs) != 1 || list.Configs[0].ID != cfg.ID {
		t.Fatalf("list = %+v", list)
	}
	w = request(t, app, http.MethodGet, "/api/configs/"+strconv.FormatInt(cfg.ID, 10), "", nil)
	if w.Code != 200 {
		t.Fatalf("get config = %d", w.Code)
	}
	w = request(t, app, http.MethodGet, "/api/configs/99999", "", nil)
	if w.Code != 404 {
		t.Fatalf("get missing config = %d", w.Code)
	}

	// Partial update keeps other schedule fields and places.
	w = request(t, app, http.MethodPut, "/api/configs/"+strconv.FormatInt(cfg.ID, 10), `{"name":"Renamed","interval_minutes":30}`, nil)
	if w.Code != 200 {
		t.Fatalf("update = %d %s", w.Code, w.Body.String())
	}
	var updated store.Config
	decodeJSONBody(t, w, &updated)
	if updated.Name != "Renamed" || updated.IntervalMinutes != 30 || updated.MorningStart != "07:00" || len(updated.Origins) != 1 {
		t.Fatalf("updated config = %+v", updated)
	}
	w = request(t, app, http.MethodPut, "/api/configs/"+strconv.FormatInt(cfg.ID, 10), `{"name":"Renamed","interval_minutes":0}`, nil)
	if w.Code != 400 {
		t.Fatalf("update interval 0 = %d, want 400", w.Code)
	}

	// Global settings update seeds the next config.
	w = request(t, app, http.MethodPut, "/api/settings", `{"timezone":"Europe/Amsterdam","morning_start":"06:30","morning_end":"08:30","evening_start":"15:30","evening_end":"17:30","interval_minutes":20}`, nil)
	if w.Code != 200 {
		t.Fatalf("update settings = %d %s", w.Code, w.Body.String())
	}
	_ = ctx
	w = request(t, app, http.MethodPost, "/api/configs", testConfigBody, nil)
	if w.Code != 201 {
		t.Fatalf("create seeded = %d %s", w.Code, w.Body.String())
	}
	var seeded store.Config
	decodeJSONBody(t, w, &seeded)
	if seeded.IntervalMinutes != 20 || seeded.MorningStart != "06:30" || seeded.EveningEnd != "17:30" {
		t.Fatalf("seeded config = %+v", seeded)
	}

	// Delete.
	w = request(t, app, http.MethodDelete, "/api/configs/"+strconv.FormatInt(seeded.ID, 10), "", nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", w.Code)
	}
	w = request(t, app, http.MethodDelete, "/api/configs/"+strconv.FormatInt(seeded.ID, 10), "", nil)
	if w.Code != 404 {
		t.Fatalf("delete again = %d", w.Code)
	}
}

func TestDashboardAndExportsAPI(t *testing.T) {
	app, st := newTestApp(t, OIDCConfig{Enabled: false}, nil)
	ctx := context.Background()
	// Empty dashboard.
	w := request(t, app, http.MethodGet, "/api/dashboard", "", nil)
	if w.Code != 200 {
		t.Fatalf("empty dashboard = %d %s", w.Code, w.Body.String())
	}
	var empty struct {
		Config *store.Config `json:"config"`
		Series []any         `json:"series"`
	}
	decodeJSONBody(t, w, &empty)
	if empty.Config != nil || len(empty.Series) != 0 {
		t.Fatalf("empty dashboard = %+v", empty)
	}

	cfg, err := st.CreateConfig(ctx, store.Config{
		Name: "Commute", Enabled: true, Timezone: "Europe/Amsterdam",
		MorningStart: "07:00", MorningEnd: "09:00", EveningStart: "16:00", EveningEnd: "18:00", IntervalMinutes: 15,
		Origins: []store.Place{
			{PlaceID: "o1", Label: "Home", Latitude: 52.1, Longitude: 4.1},
			{PlaceID: "o2", Label: "Office", Latitude: 52.2, Longitude: 4.2},
		},
		Destinations: []store.Place{{PlaceID: "d1", Label: "Work", Latitude: 52.3, Longitude: 4.3}},
	})
	if err != nil {
		t.Fatal(err)
	}
	o0, o1, d0 := cfg.Origins[0].Ref, cfg.Origins[1].Ref, cfg.Destinations[0].Ref
	slot := time.Date(2026, 1, 5, 6, 0, 0, 0, time.UTC)
	mID, _, _ := st.CreateRunIfAbsent(ctx, cfg.ID, "morning", slot, "2026-01-05", slot)
	d1, d2, d3, d4 := 600, 900, 700, 100
	if err := st.FinishRun(ctx, mID, "ok", "", slot, []store.MeasurementInput{
		{OriginIndex: 0, DestinationIndex: 0, OriginPlaceRef: o0, DestinationRef: d0, DurationSeconds: &d1, DistanceMeters: &d2, Status: "ok"},
		{OriginIndex: 1, DestinationIndex: 0, OriginPlaceRef: o1, DestinationRef: d0, DurationSeconds: &d2, DistanceMeters: &d2, Status: "ok"},
	}); err != nil {
		t.Fatal(err)
	}
	eSlot := time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC)
	eID, _, _ := st.CreateRunIfAbsent(ctx, cfg.ID, "evening", eSlot, "2026-01-05", eSlot)
	if err := st.FinishRun(ctx, eID, "partial", "1 of 2 cells failed: no route", eSlot, []store.MeasurementInput{
		{OriginIndex: 0, DestinationIndex: 0, OriginPlaceRef: d0, DestinationRef: o0, DurationSeconds: &d3, DistanceMeters: &d1, Status: "ok"},
		{OriginIndex: 1, DestinationIndex: 0, OriginPlaceRef: d0, DestinationRef: o1, DurationSeconds: &d4, Status: "failed", Error: "no route"},
	}); err != nil {
		t.Fatal(err)
	}

	idStr := strconv.FormatInt(cfg.ID, 10)
	w = request(t, app, http.MethodGet, "/api/dashboard?config_id="+idStr+"&from=2026-01-05&to=2026-01-05", "", nil)
	if w.Code != 200 {
		t.Fatalf("dashboard = %d %s", w.Code, w.Body.String())
	}
	var dash struct {
		Config  store.Config                        `json:"config"`
		Range   struct{ From, To, Timezone string } `json:"range"`
		Summary struct {
			TotalMeasurements  int      `json:"total_measurements"`
			OKMeasurements     int      `json:"ok_measurements"`
			FailedMeasurements int      `json:"failed_measurements"`
			AvgMorningSeconds  *float64 `json:"avg_morning_seconds"`
			AvgEveningSeconds  *float64 `json:"avg_evening_seconds"`
		} `json:"summary"`
		Series     []store.SeriesPoint     `json:"series"`
		PairSeries []store.PairSeriesPoint `json:"pair_series"`
		Pairs      []store.PairSummary     `json:"pairs"`
		RecentRuns []store.Run             `json:"recent_runs"`
		Status     struct {
			GoogleAPIConfigured bool       `json:"google_api_configured"`
			LastRun             *store.Run `json:"last_run"`
			NextRun             *struct {
				Direction   string    `json:"direction"`
				LocalDate   string    `json:"local_date"`
				ScheduledAt time.Time `json:"scheduled_at"`
			} `json:"next_run"`
		} `json:"status"`
	}
	decodeJSONBody(t, w, &dash)
	if dash.Config.ID != cfg.ID || dash.Range.From != "2026-01-05" || dash.Range.To != "2026-01-05" || dash.Range.Timezone != "Europe/Amsterdam" {
		t.Fatalf("dashboard envelope = %+v", dash.Range)
	}
	if dash.Summary.TotalMeasurements != 4 || dash.Summary.OKMeasurements != 3 || dash.Summary.FailedMeasurements != 1 {
		t.Fatalf("dashboard summary = %+v", dash.Summary)
	}
	if dash.Summary.AvgMorningSeconds == nil || *dash.Summary.AvgMorningSeconds != 750 ||
		dash.Summary.AvgEveningSeconds == nil || *dash.Summary.AvgEveningSeconds != 700 {
		t.Fatalf("dashboard avgs = %v / %v", dash.Summary.AvgMorningSeconds, dash.Summary.AvgEveningSeconds)
	}
	if len(dash.Series) != 2 || len(dash.Pairs) != 2 || len(dash.PairSeries) != 4 || len(dash.RecentRuns) != 2 {
		t.Fatalf("dashboard lengths series=%d pairs=%d pair_series=%d runs=%d", len(dash.Series), len(dash.Pairs), len(dash.PairSeries), len(dash.RecentRuns))
	}
	if dash.Pairs[0].OriginLabel != "Home" || dash.Pairs[0].DestinationLabel != "Work" || dash.Pairs[0].Evening.OKCount != 1 || dash.Pairs[0].Evening.FailedCount != 0 {
		t.Fatalf("pair 0 = %+v", dash.Pairs[0])
	}
	if dash.Pairs[1].Evening.FailedCount != 1 || dash.Pairs[1].Evening.AvgDurationSeconds != nil {
		t.Fatalf("pair 1 = %+v", dash.Pairs[1])
	}
	if dash.Status.GoogleAPIConfigured {
		t.Fatal("status.google_api_configured = true, want false for test app")
	}
	if dash.Status.LastRun == nil || dash.Status.LastRun.Trigger != "schedule" {
		t.Fatalf("status.last_run = %+v", dash.Status.LastRun)
	}
	if dash.Status.NextRun == nil || dash.Status.NextRun.LocalDate == "" || dash.Status.NextRun.ScheduledAt.IsZero() ||
		(dash.Status.NextRun.Direction != "morning" && dash.Status.NextRun.Direction != "evening") {
		t.Fatalf("status.next_run = %+v", dash.Status.NextRun)
	}

	for _, target := range []string{
		"/api/dashboard?from=nope",
		"/api/dashboard?from=2026-01-06&to=2026-01-05",
		"/api/dashboard?config_id=abc",
		"/api/export/raw.csv?direction=sideways",
		"/api/export/raw.csv?status=partial",
		"/api/export/summary.csv?from=nope",
		"/api/export/raw.csv?origin_index=0",
		"/api/export/raw.csv?origin_index=-1&destination_index=0",
		"/api/export/summary.csv?origin_index=x&destination_index=0",
	} {
		w := request(t, app, http.MethodGet, target, "", nil)
		if w.Code != 400 {
			t.Fatalf("GET %s = %d %s, want 400", target, w.Code, w.Body.String())
		}
	}

	// Raw CSV with direction filter.
	w = request(t, app, http.MethodGet, "/api/export/raw.csv?config_id="+idStr+"&direction=morning", "", nil)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "text/csv") || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("raw csv response = %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Header().Get("Content-Disposition"))
	}
	rows, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse raw csv: %v", err)
	}
	if len(rows) != 3 || strings.Join(rows[0], ",") != "timestamp,config_id,config_name,direction,origin,destination,duration_seconds,distance_meters,status,error" {
		t.Fatalf("raw rows = %+v", rows)
	}
	if rows[1][3] != "morning" || rows[1][4] != "Home" || rows[1][5] != "Work" || rows[1][6] != "600" || rows[1][8] != "ok" {
		t.Fatalf("raw row 1 = %+v", rows[1])
	}
	// Filter to failed cells keeps empty duration.
	w = request(t, app, http.MethodGet, "/api/export/raw.csv?config_id="+idStr+"&status=failed", "", nil)
	rows, _ = csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if len(rows) != 2 || rows[1][3] != "evening" || rows[1][4] != "Work" || rows[1][5] != "Office" || rows[1][6] != "" || rows[1][8] != "failed" || rows[1][9] != "no route" {
		t.Fatalf("failed raw rows = %+v", rows)
	}

	// Summary CSV.
	w = request(t, app, http.MethodGet, "/api/export/summary.csv?config_id="+idStr, "", nil)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Disposition"), "summary") {
		t.Fatalf("summary csv response = %d %q", w.Code, w.Header().Get("Content-Disposition"))
	}
	rows, err = csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse summary csv: %v", err)
	}
	if len(rows) != 5 || rows[0][0] != "config_id" || rows[0][12] != "avg_distance_meters" {
		t.Fatalf("summary rows = %+v", rows)
	}
	// A failed evening summary row has empty average duration.
	foundFailedSummary := false
	for _, row := range rows[1:] {
		if row[1] == "Commute" && row[4] == "Work" && row[5] == "Office" {
			foundFailedSummary = true
			if row[7] != "0" || row[8] != "1" || row[9] != "" {
				t.Fatalf("failed summary row = %+v", row)
			}
		}
	}
	if !foundFailedSummary {
		t.Fatalf("missing failed summary row: %+v", rows)
	}

	// Pair-filtered raw and summary exports.
	w = request(t, app, http.MethodGet, "/api/export/raw.csv?config_id="+idStr+"&direction=morning&origin_index=1&destination_index=0", "", nil)
	if w.Code != 200 {
		t.Fatalf("pair raw csv = %d %s", w.Code, w.Body.String())
	}
	rows, err = csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse pair raw csv: %v", err)
	}
	if len(rows) != 2 || rows[1][4] != "Office" || rows[1][5] != "Work" || rows[1][6] != "900" {
		t.Fatalf("pair raw rows = %+v", rows)
	}
	w = request(t, app, http.MethodGet, "/api/export/summary.csv?config_id="+idStr+"&origin_index=0&destination_index=0", "", nil)
	if w.Code != 200 {
		t.Fatalf("pair summary csv = %d %s", w.Code, w.Body.String())
	}
	rows, err = csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse pair summary csv: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("pair summary rows = %+v, want header + 2 directions", rows)
	}
	seenPairs := map[string]bool{}
	for _, row := range rows[1:] {
		seenPairs[row[4]+"->"+row[5]] = true
	}
	if len(seenPairs) != 2 || !seenPairs["Home->Work"] || !seenPairs["Work->Home"] {
		t.Fatalf("pair summary rows not filtered to pair 0/0: %+v", rows)
	}
}

func TestDuplicatePauseRunNowAndStatus(t *testing.T) {
	app, _ := newTestApp(t, OIDCConfig{Enabled: false}, nil)
	// Create original config.
	w := request(t, app, http.MethodPost, "/api/configs", testConfigBody, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	var original store.Config
	decodeJSONBody(t, w, &original)
	idStr := strconv.FormatInt(original.ID, 10)

	// Duplicate: copies schedule/places, suffix name, starts paused.
	w = request(t, app, http.MethodPost, "/api/configs/"+idStr+"/duplicate", "", nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("duplicate = %d %s", w.Code, w.Body.String())
	}
	var dup store.Config
	decodeJSONBody(t, w, &dup)
	if dup.ID == original.ID || dup.Name != "Commute (copy)" || dup.Enabled || len(dup.Origins) != 1 || len(dup.Destinations) != 1 || dup.MorningStart != original.MorningStart || dup.IntervalMinutes != original.IntervalMinutes {
		t.Fatalf("duplicated config = %+v", dup)
	}
	if w := request(t, app, http.MethodPost, "/api/configs/99999/duplicate", "", nil); w.Code != 404 {
		t.Fatalf("duplicate missing = %d", w.Code)
	}

	// Quick pause/resume partial update preserves everything else.
	w = request(t, app, http.MethodPut, "/api/configs/"+idStr, `{"enabled":false}`, nil)
	if w.Code != 200 {
		t.Fatalf("pause = %d %s", w.Code, w.Body.String())
	}
	var paused store.Config
	decodeJSONBody(t, w, &paused)
	if paused.Enabled || paused.Name != original.Name || len(paused.Origins) != 1 || paused.IntervalMinutes != original.IntervalMinutes {
		t.Fatalf("paused config = %+v", paused)
	}
	w = request(t, app, http.MethodPut, "/api/configs/"+idStr, `{"enabled":true}`, nil)
	if w.Code != 200 {
		t.Fatalf("resume = %d %s", w.Code, w.Body.String())
	}
	var resumed store.Config
	decodeJSONBody(t, w, &resumed)
	if !resumed.Enabled || resumed.Name != original.Name {
		t.Fatalf("resumed config = %+v", resumed)
	}

	// Run now queues both directions as manual runs.
	w = request(t, app, http.MethodPost, "/api/configs/"+idStr+"/run", "", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("run now = %d %s", w.Code, w.Body.String())
	}
	var runResp struct {
		Runs []store.Run `json:"runs"`
	}
	decodeJSONBody(t, w, &runResp)
	if len(runResp.Runs) != 2 {
		t.Fatalf("run now runs = %+v", runResp.Runs)
	}
	seen := map[string]bool{}
	for _, r := range runResp.Runs {
		seen[r.Direction] = true
		if r.Trigger != "manual" || r.ID == 0 {
			t.Fatalf("queued run = %+v", r)
		}
	}
	if !seen["morning"] || !seen["evening"] {
		t.Fatalf("run now directions = %+v", seen)
	}
	// Let the background stub executions finish before store cleanup.
	app.traffic.Wait()
	if w := request(t, app, http.MethodPost, "/api/configs/99999/run", "", nil); w.Code != 404 {
		t.Fatalf("run now missing = %d", w.Code)
	}

	// Dashboard status exposes last run, next run, and API config state.
	w = request(t, app, http.MethodGet, "/api/dashboard?config_id="+idStr, "", nil)
	if w.Code != 200 {
		t.Fatalf("dashboard = %d %s", w.Code, w.Body.String())
	}
	var dash struct {
		Status struct {
			GoogleAPIConfigured bool       `json:"google_api_configured"`
			LastRun             *store.Run `json:"last_run"`
			NextRun             *struct {
				Direction   string    `json:"direction"`
				LocalDate   string    `json:"local_date"`
				ScheduledAt time.Time `json:"scheduled_at"`
			} `json:"next_run"`
		} `json:"status"`
	}
	decodeJSONBody(t, w, &dash)
	if dash.Status.GoogleAPIConfigured || dash.Status.LastRun == nil || dash.Status.LastRun.Trigger != "manual" {
		t.Fatalf("dashboard status = %+v", dash.Status)
	}
	if dash.Status.NextRun == nil || dash.Status.NextRun.LocalDate == "" {
		t.Fatalf("dashboard next_run = %+v", dash.Status.NextRun)
	}
}

func TestPlacesProxyAPI(t *testing.T) {
	places := &stubPlaces{
		suggestions: []googleapi.PlaceSuggestion{{PlaceID: "p1", Label: "Dam Square, Amsterdam", Secondary: "Amsterdam"}},
		place:       googleapi.Place{PlaceID: "p1", Label: "Dam Square, Amsterdam, Netherlands", Latitude: 52.3731, Longitude: 4.8926},
	}
	app, _ := newTestApp(t, OIDCConfig{Enabled: false}, places)
	w := request(t, app, http.MethodGet, "/api/places/autocomplete?q=Dam", "", nil)
	if w.Code != 200 || places.lastQuery != "Dam" {
		t.Fatalf("autocomplete = %d %s query=%q", w.Code, w.Body.String(), places.lastQuery)
	}
	var ac struct {
		Suggestions []googleapi.PlaceSuggestion `json:"suggestions"`
	}
	decodeJSONBody(t, w, &ac)
	if len(ac.Suggestions) != 1 || ac.Suggestions[0].PlaceID != "p1" || ac.Suggestions[0].Label != "Dam Square, Amsterdam" {
		t.Fatalf("suggestions = %+v", ac)
	}
	w = request(t, app, http.MethodGet, "/api/places/details?place_id=p1", "", nil)
	if w.Code != 200 || places.lastPlaceID != "p1" {
		t.Fatalf("details = %d %s id=%q", w.Code, w.Body.String(), places.lastPlaceID)
	}
	var place map[string]any
	decodeJSONBody(t, w, &place)
	if place["place_id"] != "p1" || place["label"] != "Dam Square, Amsterdam, Netherlands" || place["latitude"].(float64) != 52.3731 {
		t.Fatalf("details = %+v", place)
	}
	w = request(t, app, http.MethodGet, "/api/places/autocomplete?q=", "", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"suggestions":[]`) {
		t.Fatalf("empty query = %d %s", w.Code, w.Body.String())
	}
	w = request(t, app, http.MethodGet, "/api/places/details", "", nil)
	if w.Code != 400 {
		t.Fatalf("missing place_id = %d", w.Code)
	}

	places.autocompleteE = googleapi.ErrGoogleKeyMissing
	w = request(t, app, http.MethodGet, "/api/places/autocomplete?q=Dam", "", nil)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "GOOGLE_API_KEY") {
		t.Fatalf("missing key = %d %s", w.Code, w.Body.String())
	}
	places.autocompleteE = errors.New("upstream down")
	w = request(t, app, http.MethodGet, "/api/places/autocomplete?q=Dam", "", nil)
	if w.Code != 502 {
		t.Fatalf("upstream failure = %d %s", w.Code, w.Body.String())
	}
}

func TestOIDCSessionAuthAndLogout(t *testing.T) {
	oidcCfg := OIDCConfig{
		Enabled:     true,
		IssuerURL:   "https://authelia.example.test",
		ClientID:    "traffiqueu",
		RedirectURL: "https://traffiqueu.example.com/api/auth/oidc/callback",
		LogoutURL:   "https://authelia.example.test/logout",
	}
	app, st := newTestApp(t, oidcCfg, nil)

	// Unauthenticated behavior.
	w := request(t, app, http.MethodGet, "/", "", nil)
	if w.Code != http.StatusFound || !strings.HasPrefix(w.Header().Get("Location"), "/login?next=") {
		t.Fatalf("unauth page = %d %q", w.Code, w.Header().Get("Location"))
	}
	w = request(t, app, http.MethodGet, "/api/configs", "", nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauth API = %d %s", w.Code, w.Body.String())
	}
	w = request(t, app, http.MethodGet, "/api/auth/oidc/config", "", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":true`) {
		t.Fatalf("oidc config = %d %s", w.Code, w.Body.String())
	}
	w = request(t, app, http.MethodGet, "/login?next=/configs", "", nil)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("login page = %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	// Callback without state cookies is rejected before contacting the IdP.
	w = request(t, app, http.MethodGet, "/api/auth/oidc/callback?state=x&code=y", "", nil)
	if w.Code != 400 {
		t.Fatalf("callback state mismatch = %d %s", w.Code, w.Body.String())
	}

	// Put a session directly (the full exchange is tested in oidc tests).
	user := store.SessionUser{Subject: "https://authelia.example.test|sub-1", Email: "alice@example.com", Name: "Alice", Username: "alice"}
	sessionID := "test-session-id"
	if err := st.PutSession(context.Background(), sessionID, testClock().Add(time.Hour), user); err != nil {
		t.Fatal(err)
	}
	ck := &http.Cookie{Name: "session", Value: sessionID}
	w = request(t, app, http.MethodGet, "/", "", nil, ck)
	if w.Code != 200 {
		t.Fatalf("auth page = %d %s", w.Code, w.Body.String())
	}
	w = request(t, app, http.MethodGet, "/api/me", "", nil, ck)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"username":"alice"`) || !strings.Contains(w.Body.String(), `"name":"Alice"`) {
		t.Fatalf("auth me = %d %s", w.Code, w.Body.String())
	}
	w = request(t, app, http.MethodGet, "/api/configs", "", nil, ck)
	if w.Code != 200 {
		t.Fatalf("auth configs = %d %s", w.Code, w.Body.String())
	}

	// Same-origin guard on mutations.
	w = request(t, app, http.MethodPost, "/api/configs", `{}`, map[string]string{"Origin": "https://evil.example"}, ck)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d %s", w.Code, w.Body.String())
	}
	w = request(t, app, http.MethodPost, "/api/configs", `{}`, map[string]string{"Origin": "https://traffiqueu.example.com"}, ck)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("same-origin POST empty body = %d %s", w.Code, w.Body.String())
	}

	// Logout deletes the session and redirects to Authelia with rd.
	w = request(t, app, http.MethodGet, "/api/auth/oidc/logout", "", nil, ck)
	if w.Code != http.StatusFound {
		t.Fatalf("logout = %d", w.Code)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil || loc.Host != "authelia.example.test" || loc.Path != "/logout" || loc.Query().Get("rd") != "/" {
		t.Fatalf("logout location = %q", w.Header().Get("Location"))
	}
	w = request(t, app, http.MethodGet, "/api/me", "", nil, ck)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout = %d %s", w.Code, w.Body.String())
	}
}

func TestSameOriginAllowsMatchingRequestHost(t *testing.T) {
	app, _ := newTestApp(t, OIDCConfig{Enabled: false}, nil)
	req := httptest.NewRequest(http.MethodPost, "http://localhost:6270/api/configs", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:6270")
	w := httptest.NewRecorder()
	app.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("matching origin = %d %s, want validation 400 not 403", w.Code, w.Body.String())
	}
}
