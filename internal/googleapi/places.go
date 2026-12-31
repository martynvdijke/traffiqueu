package googleapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// PlaceSuggestion is one Places Autocomplete suggestion returned to the browser.
type PlaceSuggestion struct {
	PlaceID   string `json:"place_id"`
	Label     string `json:"label"`
	Secondary string `json:"secondary"`
}

// PlacesClient proxies Google Places API (New) calls so the API key stays server-side.
type PlacesClient interface {
	Autocomplete(ctx context.Context, query string) ([]PlaceSuggestion, error)
	Details(ctx context.Context, placeID string) (Place, error)
}

// PlacesOptions configures the Places API client.
type PlacesOptions struct {
	BaseURL    string
	HTTPClient *http.Client
}

const defaultPlacesBaseURL = "https://places.googleapis.com"

// HTTPPlacesClient calls Google Places API (New) endpoints with a server-side key.
type HTTPPlacesClient struct {
	apiKey  string
	baseURL string
	client  *http.Client
}

// NewPlacesClient builds a Places API proxy client.
func NewPlacesClient(apiKey string, opts PlacesOptions) *HTTPPlacesClient {
	c := &HTTPPlacesClient{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: strings.TrimRight(opts.BaseURL, "/"),
		client:  opts.HTTPClient,
	}
	if c.baseURL == "" {
		c.baseURL = defaultPlacesBaseURL
	}
	if c.client == nil {
		c.client = &http.Client{Timeout: 15 * time.Second}
	}
	return c
}

type autocompleteResponse struct {
	Suggestions []struct {
		PlacePrediction *struct {
			PlaceID string `json:"placeId"`
			Text    struct {
				Text string `json:"text"`
			} `json:"text"`
			StructuredFormat struct {
				MainText struct {
					Text string `json:"text"`
				} `json:"mainText"`
				SecondaryText struct {
					Text string `json:"text"`
				} `json:"secondaryText"`
			} `json:"structuredFormat"`
		} `json:"placePrediction"`
	} `json:"suggestions"`
}

// Autocomplete returns up to 8 place suggestions for query.
func (c *HTTPPlacesClient) Autocomplete(ctx context.Context, query string) ([]PlaceSuggestion, error) {
	if c.apiKey == "" {
		return nil, ErrGoogleKeyMissing
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return []PlaceSuggestion{}, nil
	}
	payload, err := json.Marshal(map[string]any{"input": query})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/places:autocomplete", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Goog-Api-Key", c.apiKey)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, upstreamError("Places autocomplete", resp.StatusCode, body)
	}
	var parsed autocompleteResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode Places autocomplete: %w", err)
	}
	out := []PlaceSuggestion{}
	for _, s := range parsed.Suggestions {
		if s.PlacePrediction == nil || s.PlacePrediction.PlaceID == "" {
			continue
		}
		p := s.PlacePrediction
		label := strings.TrimSpace(p.Text.Text)
		if label == "" {
			label = strings.TrimSpace(strings.TrimSpace(p.StructuredFormat.MainText.Text + " " + p.StructuredFormat.SecondaryText.Text))
		}
		if label == "" {
			continue
		}
		out = append(out, PlaceSuggestion{
			PlaceID:   p.PlaceID,
			Label:     label,
			Secondary: strings.TrimSpace(p.StructuredFormat.SecondaryText.Text),
		})
		if len(out) >= 8 {
			break
		}
	}
	return out, nil
}

type placeDetailsResponse struct {
	ID          string `json:"id"`
	DisplayName struct {
		Text string `json:"text"`
	} `json:"displayName"`
	FormattedAddress string `json:"formattedAddress"`
	Location         struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
	} `json:"location"`
}

// Details resolves a place id into stored coordinates and a display label.
func (c *HTTPPlacesClient) Details(ctx context.Context, placeID string) (Place, error) {
	if c.apiKey == "" {
		return Place{}, ErrGoogleKeyMissing
	}
	placeID = strings.TrimSpace(placeID)
	if placeID == "" || len(placeID) > 512 {
		return Place{}, fmt.Errorf("invalid place_id")
	}
	endpoint := c.baseURL + "/v1/places/" + url.PathEscape(placeID) + "?languageCode=en"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Place{}, err
	}
	req.Header.Set("X-Goog-Api-Key", c.apiKey)
	// Places API (New) selects response fields with X-Goog-FieldMask.
	req.Header.Set("X-Goog-FieldMask", "id,displayName,formattedAddress,location")
	resp, err := c.client.Do(req)
	if err != nil {
		return Place{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return Place{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return Place{}, upstreamError("Places details", resp.StatusCode, body)
	}
	var parsed placeDetailsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Place{}, fmt.Errorf("decode Places details: %w", err)
	}
	label := strings.TrimSpace(parsed.FormattedAddress)
	if label == "" {
		label = strings.TrimSpace(parsed.DisplayName.Text)
	}
	if label == "" {
		return Place{}, fmt.Errorf("place has no display label")
	}
	id := parsed.ID
	if id == "" {
		id = placeID
	}
	if parsed.Location.Latitude < -90 || parsed.Location.Latitude > 90 ||
		parsed.Location.Longitude < -180 || parsed.Location.Longitude > 180 {
		return Place{}, fmt.Errorf("place has invalid coordinates")
	}
	return Place{
		PlaceID:   id,
		Label:     label,
		Latitude:  parsed.Location.Latitude,
		Longitude: parsed.Location.Longitude,
	}, nil
}

func upstreamError(prefix string, status int, body []byte) error {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	msg := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &parsed) == nil && parsed.Error.Message != "" {
		msg = parsed.Error.Message
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return fmt.Errorf("%s failed (HTTP %d): %s", prefix, status, msg)
}
