package googleapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPlacesAutocompleteAndDetails(t *testing.T) {
	var gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("X-Goog-Api-Key")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/places:autocomplete":
			_, _ = w.Write([]byte(`{"suggestions":[
				{"placePrediction":{"placeId":"place-1","text":{"text":"Dam Square, Amsterdam"},"structuredFormat":{"mainText":{"text":"Dam Square"},"secondaryText":{"text":"Amsterdam, Netherlands"}}}},
				{"queryPrediction":{}},
				{"placePrediction":{"placeId":"place-2","text":{"text":"Damrak, Amsterdam"},"structuredFormat":{"mainText":{"text":"Damrak"},"secondaryText":{"text":"Amsterdam"}}}}
			]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/places/place-1":
			mask := r.Header.Get("X-Goog-FieldMask")
			if !strings.Contains(mask, "formattedAddress") || !strings.Contains(mask, "location") {
				t.Errorf("missing field mask header: %q", mask)
			}
			if r.URL.Query().Get("languageCode") != "en" {
				t.Errorf("languageCode = %q", r.URL.Query().Get("languageCode"))
			}
			_, _ = w.Write([]byte(`{"id":"place-1","displayName":{"text":"Dam Square"},"formattedAddress":"Dam Square, Amsterdam, Netherlands","location":{"latitude":52.3731,"longitude":4.8926}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewPlacesClient("places-key", PlacesOptions{BaseURL: srv.URL})
	suggestions, err := client.Autocomplete(context.Background(), "Dam")
	if err != nil {
		t.Fatalf("autocomplete: %v", err)
	}
	if len(suggestions) != 2 || suggestions[0].PlaceID != "place-1" || suggestions[0].Label != "Dam Square, Amsterdam" || suggestions[0].Secondary != "Amsterdam, Netherlands" {
		t.Fatalf("suggestions = %+v", suggestions)
	}
	if gotKey != "places-key" {
		t.Fatalf("key header = %q", gotKey)
	}

	place, err := client.Details(context.Background(), "place-1")
	if err != nil {
		t.Fatalf("details: %v", err)
	}
	if place.PlaceID != "place-1" || place.Label != "Dam Square, Amsterdam, Netherlands" || place.Latitude != 52.3731 || place.Longitude != 4.8926 {
		t.Fatalf("place = %+v", place)
	}
}

func TestPlacesErrorsAndMissingKey(t *testing.T) {
	if _, err := NewPlacesClient("", PlacesOptions{}).Autocomplete(context.Background(), "x"); !errors.Is(err, ErrGoogleKeyMissing) {
		t.Fatalf("autocomplete missing key err = %v", err)
	}
	if _, err := NewPlacesClient("", PlacesOptions{}).Details(context.Background(), "x"); !errors.Is(err, ErrGoogleKeyMissing) {
		t.Fatalf("details missing key err = %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"message":"Places API not enabled"}}`))
	}))
	defer srv.Close()
	client := NewPlacesClient("key", PlacesOptions{BaseURL: srv.URL})
	_, err := client.Autocomplete(context.Background(), "x")
	if err == nil || !strings.Contains(err.Error(), "Places API not enabled") || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("error = %v", err)
	}
	if _, err := client.Details(context.Background(), ""); err == nil {
		t.Fatal("expected empty place_id error")
	}
}
