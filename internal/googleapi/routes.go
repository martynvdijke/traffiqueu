package googleapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ErrGoogleKeyMissing is returned when the server-side Google API key is not configured.
var ErrGoogleKeyMissing = errors.New("GOOGLE_API_KEY is not configured")

// Place is a resolved Google Places location.
type Place struct {
	PlaceID   string
	Label     string
	Latitude  float64
	Longitude float64
}

// CellResult is the measured outcome for one origin/destination cell.
type CellResult struct {
	OriginIndex      int
	DestinationIndex int
	DurationSeconds  *int
	DistanceMeters   *int
	Status           string
	Error            string
}

// RoutesClient computes a traffic-aware driving matrix.
type RoutesClient interface {
	ComputeRouteMatrix(ctx context.Context, origins, destinations []Place, departure time.Time) ([]CellResult, error)
}

// RoutesOptions configures the Routes API client. Zero values use production defaults.
type RoutesOptions struct {
	BaseURL        string
	HTTPClient     *http.Client
	MaxAttempts    int
	RetryBaseDelay time.Duration
	MaxElements    int
	MaxDimension   int
	Now            func() time.Time
}

const (
	defaultRoutesURL        = "https://routes.googleapis.com/distanceMatrix/v2:computeRouteMatrix"
	defaultRoutesMaxAttempt = 3
	defaultRetryBaseDelay   = 500 * time.Millisecond
	defaultMaxElements      = 100
	defaultMaxDimension     = 25
)

// HTTPRoutesClient calls Google's Routes API computeRouteMatrix endpoint.
type HTTPRoutesClient struct {
	apiKey         string
	baseURL        string
	client         *http.Client
	maxAttempts    int
	retryBaseDelay time.Duration
	maxElements    int
	maxDimension   int
	now            func() time.Time
}

// NewRoutesClient builds a Routes API client with bounded retries.
func NewRoutesClient(apiKey string, opts RoutesOptions) *HTTPRoutesClient {
	c := &HTTPRoutesClient{
		apiKey:         strings.TrimSpace(apiKey),
		baseURL:        opts.BaseURL,
		client:         opts.HTTPClient,
		maxAttempts:    opts.MaxAttempts,
		retryBaseDelay: opts.RetryBaseDelay,
		maxElements:    opts.MaxElements,
		maxDimension:   opts.MaxDimension,
		now:            opts.Now,
	}
	if c.baseURL == "" {
		c.baseURL = defaultRoutesURL
	}
	if c.client == nil {
		c.client = &http.Client{Timeout: 20 * time.Second}
	}
	if c.maxAttempts <= 0 {
		c.maxAttempts = defaultRoutesMaxAttempt
	}
	if c.retryBaseDelay < 0 {
		c.retryBaseDelay = 0
	} else if c.retryBaseDelay == 0 {
		c.retryBaseDelay = defaultRetryBaseDelay
	}
	if c.maxElements <= 0 {
		c.maxElements = defaultMaxElements
	}
	if c.maxDimension <= 0 {
		c.maxDimension = defaultMaxDimension
	}
	if c.now == nil {
		c.now = time.Now
	}
	return c
}

type latLng struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type location struct {
	LatLng latLng `json:"latLng"`
}

type waypoint struct {
	Location location `json:"location"`
}

type routeMatrixRequest struct {
	Origins           []waypoint `json:"origins"`
	Destinations      []waypoint `json:"destinations"`
	TravelMode        string     `json:"travelMode"`
	RoutingPreference string     `json:"routingPreference"`
	DepartureTime     string     `json:"departureTime,omitempty"`
}

type matrixElement struct {
	OriginIndex      int             `json:"originIndex"`
	DestinationIndex int             `json:"destinationIndex"`
	Duration         json.RawMessage `json:"duration"`
	DistanceMeters   *int            `json:"distanceMeters"`
	Condition        string          `json:"condition"`
	Status           *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"status"`
}

// ComputeRouteMatrix returns one CellResult for every Cartesian cell. Chunks are
// kept within conservative Routes API limits and each HTTP request is attempted
// up to MaxAttempts times with a short exponential backoff. Exhausted cell
// results are marked failed with the error and never carry fabricated durations.
func (c *HTTPRoutesClient) ComputeRouteMatrix(ctx context.Context, origins, destinations []Place, departure time.Time) ([]CellResult, error) {
	if len(origins) == 0 || len(destinations) == 0 {
		return []CellResult{}, nil
	}
	if c.apiKey == "" {
		return nil, ErrGoogleKeyMissing
	}
	results := make([]CellResult, len(origins)*len(destinations))
	for i := range results {
		results[i] = CellResult{
			OriginIndex:      i / len(destinations),
			DestinationIndex: i % len(destinations),
			Status:           "failed",
			Error:            "no route result returned",
		}
	}

	originChunkSize := c.maxDimension
	if c.maxElements < originChunkSize {
		originChunkSize = c.maxElements
	}
	if originChunkSize < 1 {
		originChunkSize = 1
	}
	for _, oc := range chunkIndices(len(origins), originChunkSize) {
		destChunkSize := c.maxDimension
		maxDests := c.maxElements / len(oc)
		if maxDests < 1 {
			maxDests = 1
		}
		if maxDests < destChunkSize {
			destChunkSize = maxDests
		}
		for _, dc := range chunkIndices(len(destinations), destChunkSize) {
			elements, err := c.callChunk(ctx, origins, destinations, oc, dc, departure)
			if err != nil {
				for _, oi := range oc {
					for _, di := range dc {
						results[oi*len(destinations)+di] = CellResult{
							OriginIndex:      oi,
							DestinationIndex: di,
							Status:           "failed",
							Error:            fmt.Sprintf("routes API request failed after %d attempt(s): %v", c.maxAttempts, err),
						}
					}
				}
				continue
			}
			for _, el := range elements {
				if el.OriginIndex < 0 || el.OriginIndex >= len(oc) || el.DestinationIndex < 0 || el.DestinationIndex >= len(dc) {
					continue
				}
				oi := oc[el.OriginIndex]
				di := dc[el.DestinationIndex]
				results[oi*len(destinations)+di] = parseCellResult(oi, di, el)
			}
		}
	}
	return results, nil
}

func chunkIndices(n, size int) [][]int {
	if size <= 0 {
		size = defaultMaxDimension
	}
	var out [][]int
	for start := 0; start < n; start += size {
		end := start + size
		if end > n {
			end = n
		}
		idx := make([]int, 0, end-start)
		for i := start; i < end; i++ {
			idx = append(idx, i)
		}
		out = append(out, idx)
	}
	return out
}

func (c *HTTPRoutesClient) callChunk(ctx context.Context, origins, destinations []Place, originIdx, destIdx []int, departure time.Time) ([]matrixElement, error) {
	reqBody := routeMatrixRequest{
		Origins:           make([]waypoint, 0, len(originIdx)),
		Destinations:      make([]waypoint, 0, len(destIdx)),
		TravelMode:        "DRIVE",
		RoutingPreference: "TRAFFIC_AWARE",
	}
	// Routes API rejects a past departureTime for DRIVE requests. Scheduled slots
	// fire at "now", so send an explicit time only when it is safely in the future
	// (for example a manual/future run); otherwise omit it and Google uses the
	// request time, which is the live traffic estimate for the slot.
	if departure.After(c.now().Add(30 * time.Second)) {
		reqBody.DepartureTime = departure.UTC().Format(time.RFC3339)
	}
	for _, i := range originIdx {
		reqBody.Origins = append(reqBody.Origins, waypoint{Location: location{LatLng: latLng{Latitude: origins[i].Latitude, Longitude: origins[i].Longitude}}})
	}
	for _, i := range destIdx {
		reqBody.Destinations = append(reqBody.Destinations, waypoint{Location: location{LatLng: latLng{Latitude: destinations[i].Latitude, Longitude: destinations[i].Longitude}}})
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	var lastErr error
	for attempt := 1; attempt <= c.maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Goog-Api-Key", c.apiKey)
		req.Header.Set("X-Goog-FieldMask", "originIndex,destinationIndex,duration,distanceMeters,status,condition")
		resp, err := c.client.Do(req)
		if err != nil {
			lastErr = err
		} else {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			resp.Body.Close()
			if readErr != nil {
				lastErr = readErr
			} else if resp.StatusCode == http.StatusOK {
				var elements []matrixElement
				if err := json.Unmarshal(body, &elements); err != nil {
					lastErr = fmt.Errorf("decode routes response: %w", err)
				} else {
					return elements, nil
				}
			} else {
				apiErr := fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
				if !retryableStatus(resp.StatusCode) {
					return nil, apiErr
				}
				lastErr = apiErr
			}
		}
		if attempt < c.maxAttempts && c.retryBaseDelay > 0 {
			delay := c.retryBaseDelay * time.Duration(attempt)
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
	}
	if lastErr == nil {
		lastErr = errors.New("unknown routes API error")
	}
	return nil, lastErr
}

func retryableStatus(code int) bool {
	return code == http.StatusTooManyRequests || code == http.StatusRequestTimeout || code >= 500
}

func parseCellResult(oi, di int, el matrixElement) CellResult {
	fail := func(msg string) CellResult {
		return CellResult{OriginIndex: oi, DestinationIndex: di, Status: "failed", Error: msg}
	}
	if el.Status != nil && el.Status.Code != 0 {
		msg := el.Status.Message
		if msg == "" {
			msg = fmt.Sprintf("routes status code %d", el.Status.Code)
		}
		return fail(msg)
	}
	if el.Condition != "" && el.Condition != "ROUTE_EXISTS" {
		return fail("route condition: " + el.Condition)
	}
	secs, ok := parseDurationSeconds(el.Duration)
	if !ok || secs <= 0 {
		return fail("route has no duration")
	}
	res := CellResult{
		OriginIndex:      oi,
		DestinationIndex: di,
		DurationSeconds:  &secs,
		Status:           "ok",
	}
	if el.DistanceMeters != nil && *el.DistanceMeters >= 0 {
		d := *el.DistanceMeters
		res.DistanceMeters = &d
	}
	return res
}

func parseDurationSeconds(raw json.RawMessage) (int, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	text := strings.TrimSpace(string(raw))
	if strings.HasPrefix(text, `"`) {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, false
		}
		text = s
	}
	text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), "s"))
	if text == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return int(math.Round(f)), true
}
