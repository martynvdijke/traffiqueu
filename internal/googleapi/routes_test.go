package googleapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestComputeRouteMatrixSuccessAndCellFailures(t *testing.T) {
	var gotKey, gotFieldMask string
	var gotBody routeMatrixRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("X-Goog-Api-Key")
		gotFieldMask = r.Header.Get("X-Goog-FieldMask")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"originIndex":0,"destinationIndex":0,"duration":"600s","distanceMeters":5000,"condition":"ROUTE_EXISTS"},
			{"originIndex":0,"destinationIndex":1,"duration":"901s","distanceMeters":7000,"condition":"ROUTE_EXISTS"},
			{"originIndex":1,"destinationIndex":0,"status":{"code":3,"message":"no route"}},
			{"originIndex":1,"destinationIndex":1,"condition":"ROUTE_NOT_FOUND"}
		]`))
	}))
	defer srv.Close()

	client := NewRoutesClient("test-key", RoutesOptions{
		BaseURL:        srv.URL,
		RetryBaseDelay: time.Millisecond,
		Now:            func() time.Time { return time.Date(2026, 1, 5, 5, 59, 0, 0, time.UTC) },
	})
	origins := []Place{{Latitude: 1, Longitude: 2}, {Latitude: 3, Longitude: 4}}
	destinations := []Place{{Latitude: 5, Longitude: 6}, {Latitude: 7, Longitude: 8}}
	departure := time.Date(2026, 1, 5, 6, 0, 0, 0, time.UTC)
	cells, err := client.ComputeRouteMatrix(context.Background(), origins, destinations, departure)
	if err != nil {
		t.Fatalf("compute: %v", err)
	}
	if len(cells) != 4 {
		t.Fatalf("cells len = %d", len(cells))
	}
	if gotKey != "test-key" {
		t.Fatalf("api key header = %q", gotKey)
	}
	if !strings.Contains(gotFieldMask, "originIndex") || !strings.Contains(gotFieldMask, "duration") || !strings.Contains(gotFieldMask, "status") {
		t.Fatalf("field mask = %q", gotFieldMask)
	}
	if gotBody.TravelMode != "DRIVE" || gotBody.RoutingPreference != "TRAFFIC_AWARE" {
		t.Fatalf("body routing = %+v", gotBody)
	}
	if gotBody.DepartureTime != "2026-01-05T06:00:00Z" {
		t.Fatalf("departure = %q", gotBody.DepartureTime)
	}
	if len(gotBody.Origins) != 2 || gotBody.Origins[0].Location.LatLng.Latitude != 1 || gotBody.Destinations[1].Location.LatLng.Longitude != 8 {
		t.Fatalf("waypoints = %+v", gotBody)
	}

	checkOK := func(idx, duration, distance int) {
		t.Helper()
		c := cells[idx]
		if c.Status != "ok" || c.DurationSeconds == nil || *c.DurationSeconds != duration || c.DistanceMeters == nil || *c.DistanceMeters != distance {
			t.Fatalf("cell %d = %+v, want ok %ds %dm", idx, c, duration, distance)
		}
	}
	checkOK(0, 600, 5000)
	checkOK(1, 901, 7000)
	for _, idx := range []int{2, 3} {
		c := cells[idx]
		if c.Status != "failed" || c.DurationSeconds != nil || c.DistanceMeters != nil || c.Error == "" {
			t.Fatalf("cell %d = %+v, want failed without fabricated values", idx, c)
		}
	}
	if !strings.Contains(cells[2].Error, "no route") || !strings.Contains(cells[3].Error, "ROUTE_NOT_FOUND") {
		t.Fatalf("failure messages = %q / %q", cells[2].Error, cells[3].Error)
	}
}

func TestComputeRouteMatrixOmitsPastDepartureTime(t *testing.T) {
	var gotBody routeMatrixRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode: %v", err)
		}
		_, _ = w.Write([]byte(`[{"originIndex":0,"destinationIndex":0,"duration":"60s","condition":"ROUTE_EXISTS"}]`))
	}))
	defer srv.Close()
	now := time.Date(2026, 1, 5, 6, 0, 0, 0, time.UTC)
	client := NewRoutesClient("test-key", RoutesOptions{
		BaseURL:        srv.URL,
		RetryBaseDelay: time.Millisecond,
		Now:            func() time.Time { return now },
	})
	// Slot time equal to now is "past" by the time Google sees it, so omit it.
	if _, err := client.ComputeRouteMatrix(context.Background(), []Place{{Latitude: 1, Longitude: 1}}, []Place{{Latitude: 2, Longitude: 2}}, now); err != nil {
		t.Fatal(err)
	}
	if gotBody.DepartureTime != "" {
		t.Fatalf("departureTime = %q, want omitted for live slot", gotBody.DepartureTime)
	}
	if gotBody.TravelMode != "DRIVE" || gotBody.RoutingPreference != "TRAFFIC_AWARE" {
		t.Fatalf("routing fields = %+v", gotBody)
	}
}

func TestComputeRouteMatrixRetriesThenSucceeds(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"temporarily unavailable"}}`))
			return
		}
		_, _ = w.Write([]byte(`[{"originIndex":0,"destinationIndex":0,"duration":"120s","distanceMeters":1000,"condition":"ROUTE_EXISTS"}]`))
	}))
	defer srv.Close()
	client := NewRoutesClient("test-key", RoutesOptions{
		BaseURL:        srv.URL,
		RetryBaseDelay: time.Millisecond,
		MaxAttempts:    3,
	})
	cells, err := client.ComputeRouteMatrix(context.Background(), []Place{{Latitude: 1, Longitude: 1}}, []Place{{Latitude: 2, Longitude: 2}}, time.Now())
	if err != nil {
		t.Fatalf("compute: %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("attempts = %d, want 3", attempts.Load())
	}
	if len(cells) != 1 || cells[0].Status != "ok" || cells[0].DurationSeconds == nil || *cells[0].DurationSeconds != 120 {
		t.Fatalf("cells = %+v", cells)
	}
}

func TestComputeRouteMatrixFailsAfterThreeAttempts(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`boom`))
	}))
	defer srv.Close()
	client := NewRoutesClient("test-key", RoutesOptions{
		BaseURL:        srv.URL,
		RetryBaseDelay: time.Millisecond,
		MaxAttempts:    3,
	})
	cells, err := client.ComputeRouteMatrix(context.Background(), []Place{{Latitude: 1, Longitude: 1}}, []Place{{Latitude: 2, Longitude: 2}}, time.Now())
	if err != nil {
		t.Fatalf("unexpected top-level error: %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("attempts = %d, want 3", attempts.Load())
	}
	if len(cells) != 1 || cells[0].Status != "failed" || cells[0].DurationSeconds != nil || !strings.Contains(cells[0].Error, "failed after 3 attempt") {
		t.Fatalf("cells = %+v", cells)
	}
}

func TestComputeRouteMatrixDoesNotRetryBadRequest(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"bad request"}}`))
	}))
	defer srv.Close()
	client := NewRoutesClient("test-key", RoutesOptions{BaseURL: srv.URL, RetryBaseDelay: time.Millisecond})
	cells, err := client.ComputeRouteMatrix(context.Background(), []Place{{Latitude: 1, Longitude: 1}}, []Place{{Latitude: 2, Longitude: 2}}, time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("attempts = %d, want 1", attempts.Load())
	}
	if len(cells) != 1 || cells[0].Status != "failed" || !strings.Contains(cells[0].Error, "HTTP 400") {
		t.Fatalf("cells = %+v", cells)
	}
}

func TestComputeRouteMatrixMissingKey(t *testing.T) {
	client := NewRoutesClient("", RoutesOptions{})
	_, err := client.ComputeRouteMatrix(context.Background(), []Place{{Latitude: 1, Longitude: 1}}, []Place{{Latitude: 2, Longitude: 2}}, time.Now())
	if !errors.Is(err, ErrGoogleKeyMissing) {
		t.Fatalf("err = %v, want ErrGoogleKeyMissing", err)
	}
}

func TestComputeRouteMatrixChunksRequests(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var body routeMatrixRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
			return
		}
		type el struct {
			OriginIndex      int    `json:"originIndex"`
			DestinationIndex int    `json:"destinationIndex"`
			Duration         string `json:"duration"`
			DistanceMeters   int    `json:"distanceMeters"`
			Condition        string `json:"condition"`
		}
		var out []el
		for i, o := range body.Origins {
			for j, d := range body.Destinations {
				dur := int(o.Location.LatLng.Latitude)*100 + int(d.Location.LatLng.Longitude)
				out = append(out, el{OriginIndex: i, DestinationIndex: j, Duration: fmt.Sprintf("%ds", dur), DistanceMeters: dur, Condition: "ROUTE_EXISTS"})
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()
	client := NewRoutesClient("test-key", RoutesOptions{
		BaseURL:        srv.URL,
		RetryBaseDelay: time.Millisecond,
		MaxElements:    2,
		MaxDimension:   25,
	})
	origins := []Place{{Latitude: 1, Longitude: 0}, {Latitude: 2, Longitude: 0}, {Latitude: 3, Longitude: 0}}
	destinations := []Place{{Latitude: 0, Longitude: 10}, {Latitude: 0, Longitude: 20}}
	cells, err := client.ComputeRouteMatrix(context.Background(), origins, destinations, time.Now())
	if err != nil {
		t.Fatalf("compute: %v", err)
	}
	if len(cells) != 6 {
		t.Fatalf("cells len = %d, want 6", len(cells))
	}
	if requests.Load() == 0 {
		t.Fatal("no requests made")
	}
	for oi := 0; oi < 3; oi++ {
		for di := 0; di < 2; di++ {
			c := cells[oi*2+di]
			want := (oi+1)*100 + (di+1)*10
			if c.Status != "ok" || c.DurationSeconds == nil || *c.DurationSeconds != want {
				t.Fatalf("cell (%d,%d) = %+v, want %ds", oi, di, c, want)
			}
			if c.OriginIndex != oi || c.DestinationIndex != di {
				t.Fatalf("cell indices (%d,%d) got (%d,%d)", oi, di, c.OriginIndex, c.DestinationIndex)
			}
		}
	}
}
