package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"traffiqueu/internal/googleapi"
	"traffiqueu/internal/store"
	"traffiqueu/internal/traffic"
)

func writeError(c *gin.Context, status int, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": message})
}

func decodeJSON(c *gin.Context, dst any) error {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	dec := json.NewDecoder(c.Request.Body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func parseIDParam(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(c, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}

type configPayload struct {
	Name            *string       `json:"name"`
	Enabled         *bool         `json:"enabled"`
	Timezone        string        `json:"timezone"`
	MorningStart    string        `json:"morning_start"`
	MorningEnd      string        `json:"morning_end"`
	EveningStart    string        `json:"evening_start"`
	EveningEnd      string        `json:"evening_end"`
	IntervalMinutes *int          `json:"interval_minutes"`
	Origins         []store.Place `json:"origins"`
	Destinations    []store.Place `json:"destinations"`
}

func (a *App) handleMe(c *gin.Context) {
	user := currentUser(c)
	c.JSON(http.StatusOK, gin.H{
		"authenticated": true,
		"oidc_enabled":  a.oidc.Enabled,
		"user":          user,
	})
}

func (a *App) handleListConfigs(c *gin.Context) {
	configs, err := a.store.ListConfigs(c.Request.Context())
	if err != nil {
		log.Printf("[api] list configs: %v", err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	if configs == nil {
		configs = []store.Config{}
	}
	c.JSON(http.StatusOK, gin.H{"configs": configs})
}

func (a *App) handleGetConfig(c *gin.Context) {
	id, ok := parseIDParam(c)
	if !ok {
		return
	}
	cfg, err := a.store.GetConfig(c.Request.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "config not found")
		return
	}
	if err != nil {
		log.Printf("[api] get config %d: %v", id, err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	c.JSON(http.StatusOK, cfg)
}

func (a *App) handleCreateConfig(c *gin.Context) {
	var p configPayload
	if err := decodeJSON(c, &p); err != nil {
		writeError(c, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	cfg := store.Config{Enabled: true}
	if p.Name != nil {
		cfg.Name = *p.Name
	}
	if p.Enabled != nil {
		cfg.Enabled = *p.Enabled
	}
	cfg.Timezone = strings.TrimSpace(p.Timezone)
	cfg.MorningStart = p.MorningStart
	cfg.MorningEnd = p.MorningEnd
	cfg.EveningStart = p.EveningStart
	cfg.EveningEnd = p.EveningEnd
	if p.IntervalMinutes != nil {
		if *p.IntervalMinutes < 1 || *p.IntervalMinutes > 1440 {
			writeError(c, http.StatusBadRequest, "interval_minutes must be between 1 and 1440")
			return
		}
		cfg.IntervalMinutes = *p.IntervalMinutes
	}
	if p.Origins != nil {
		cfg.Origins = p.Origins
	} else {
		cfg.Origins = []store.Place{}
	}
	if p.Destinations != nil {
		cfg.Destinations = p.Destinations
	} else {
		cfg.Destinations = []store.Place{}
	}
	if err := a.store.SeedConfigSchedule(c.Request.Context(), &cfg); err != nil {
		log.Printf("[api] seed schedule: %v", err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	if err := store.ValidateConfig(cfg); err != nil {
		writeError(c, http.StatusBadRequest, err.Error())
		return
	}
	created, err := a.store.CreateConfig(c.Request.Context(), cfg)
	if err != nil {
		log.Printf("[api] create config: %v", err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	c.JSON(http.StatusCreated, created)
}

func (a *App) handleUpdateConfig(c *gin.Context) {
	id, ok := parseIDParam(c)
	if !ok {
		return
	}
	existing, err := a.store.GetConfig(c.Request.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "config not found")
		return
	}
	if err != nil {
		log.Printf("[api] load config %d: %v", id, err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	var p configPayload
	if err := decodeJSON(c, &p); err != nil {
		writeError(c, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	cfg := existing
	if p.Name != nil {
		cfg.Name = *p.Name
	}
	if p.Enabled != nil {
		cfg.Enabled = *p.Enabled
	}
	store.MergeConfigSchedule(&cfg, strings.TrimSpace(p.Timezone), p.MorningStart, p.MorningEnd, p.EveningStart, p.EveningEnd, 0)
	if p.IntervalMinutes != nil {
		if *p.IntervalMinutes < 1 || *p.IntervalMinutes > 1440 {
			writeError(c, http.StatusBadRequest, "interval_minutes must be between 1 and 1440")
			return
		}
		cfg.IntervalMinutes = *p.IntervalMinutes
	}
	if p.Origins != nil {
		cfg.Origins = p.Origins
	}
	if p.Destinations != nil {
		cfg.Destinations = p.Destinations
	}
	if err := store.ValidateConfig(cfg); err != nil {
		writeError(c, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := a.store.UpdateConfig(c.Request.Context(), cfg)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "config not found")
		return
	}
	if err != nil {
		log.Printf("[api] update config %d: %v", id, err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	c.JSON(http.StatusOK, updated)
}

func (a *App) handleDuplicateConfig(c *gin.Context) {
	id, ok := parseIDParam(c)
	if !ok {
		return
	}
	existing, err := a.store.GetConfig(c.Request.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "config not found")
		return
	}
	if err != nil {
		log.Printf("[api] load config %d for duplicate: %v", id, err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	dup := existing
	dup.ID = 0
	dup.Enabled = false
	dup.Name = existing.Name + " (copy)"
	if len(dup.Name) > 160 {
		// Names have a 160-byte validation limit; keep the original if a suffix
		// would overflow it. Duplicate names are allowed.
		dup.Name = existing.Name
	}
	dup.CreatedAt = time.Time{}
	dup.UpdatedAt = time.Time{}
	dup.Origins = append([]store.Place{}, existing.Origins...)
	dup.Destinations = append([]store.Place{}, existing.Destinations...)
	created, err := a.store.CreateConfig(c.Request.Context(), dup)
	if err != nil {
		log.Printf("[api] duplicate config %d: %v", id, err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	c.JSON(http.StatusCreated, created)
}

func (a *App) handleRunConfigNow(c *gin.Context) {
	id, ok := parseIDParam(c)
	if !ok {
		return
	}
	cfg, err := a.store.GetConfig(c.Request.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "config not found")
		return
	}
	if err != nil {
		log.Printf("[api] load config %d for run now: %v", id, err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	runs, err := a.traffic.TriggerRunNow(c.Request.Context(), cfg)
	if err != nil {
		log.Printf("[api] trigger manual run for config %d: %v", id, err)
		writeError(c, http.StatusInternalServerError, "could not queue manual run")
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"runs": runs})
}

func (a *App) handleDeleteConfig(c *gin.Context) {
	id, ok := parseIDParam(c)
	if !ok {
		return
	}
	err := a.store.DeleteConfig(c.Request.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "config not found")
		return
	}
	if err != nil {
		log.Printf("[api] delete config %d: %v", id, err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *App) handleGetSettings(c *gin.Context) {
	sch, err := a.store.GetSettings(c.Request.Context())
	if err != nil {
		log.Printf("[api] get settings: %v", err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	c.JSON(http.StatusOK, sch)
}

type settingsPayload struct {
	Timezone        string `json:"timezone"`
	MorningStart    string `json:"morning_start"`
	MorningEnd      string `json:"morning_end"`
	EveningStart    string `json:"evening_start"`
	EveningEnd      string `json:"evening_end"`
	IntervalMinutes *int   `json:"interval_minutes"`
}

func (a *App) handleUpdateSettings(c *gin.Context) {
	var p settingsPayload
	if err := decodeJSON(c, &p); err != nil {
		writeError(c, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	current, err := a.store.GetSettings(c.Request.Context())
	if err != nil {
		log.Printf("[api] get settings: %v", err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	if strings.TrimSpace(p.Timezone) != "" {
		current.Timezone = strings.TrimSpace(p.Timezone)
	}
	if p.MorningStart != "" {
		current.MorningStart = p.MorningStart
	}
	if p.MorningEnd != "" {
		current.MorningEnd = p.MorningEnd
	}
	if p.EveningStart != "" {
		current.EveningStart = p.EveningStart
	}
	if p.EveningEnd != "" {
		current.EveningEnd = p.EveningEnd
	}
	if p.IntervalMinutes != nil {
		current.IntervalMinutes = *p.IntervalMinutes
	}
	if err := store.ValidateSchedule(current); err != nil {
		writeError(c, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := a.store.UpdateSettings(c.Request.Context(), current)
	if err != nil {
		log.Printf("[api] update settings: %v", err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	c.JSON(http.StatusOK, updated)
}

func resolveDateRange(fromRaw, toRaw string, loc *time.Location, now time.Time) (string, string, error) {
	const layout = "2006-01-02"
	localNow := now.In(loc)
	today := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	var from, to time.Time
	var err error
	if strings.TrimSpace(toRaw) == "" {
		to = today
	} else {
		to, err = time.ParseInLocation(layout, strings.TrimSpace(toRaw), loc)
		if err != nil {
			return "", "", errors.New("to must use YYYY-MM-DD")
		}
	}
	if strings.TrimSpace(fromRaw) == "" {
		from = to.AddDate(0, 0, -29)
	} else {
		from, err = time.ParseInLocation(layout, strings.TrimSpace(fromRaw), loc)
		if err != nil {
			return "", "", errors.New("from must use YYYY-MM-DD")
		}
	}
	if from.After(to) {
		return "", "", errors.New("from must be on or before to")
	}
	return from.Format(layout), to.Format(layout), nil
}

func (a *App) handleDashboard(c *gin.Context) {
	ctx := c.Request.Context()
	var cfg *store.Config
	var timezone string
	if raw := strings.TrimSpace(c.Query("config_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			writeError(c, http.StatusBadRequest, "invalid config_id")
			return
		}
		loaded, err := a.store.GetConfig(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			writeError(c, http.StatusNotFound, "config not found")
			return
		}
		if err != nil {
			log.Printf("[api] dashboard load config: %v", err)
			writeError(c, http.StatusInternalServerError, "internal server error")
			return
		}
		cfg = &loaded
		timezone = loaded.Timezone
	} else {
		configs, err := a.store.ListConfigs(ctx)
		if err != nil {
			log.Printf("[api] dashboard list configs: %v", err)
			writeError(c, http.StatusInternalServerError, "internal server error")
			return
		}
		if len(configs) > 0 {
			cfg = &configs[0]
			timezone = cfg.Timezone
		}
	}
	if timezone == "" {
		if sch, err := a.store.GetSettings(ctx); err == nil {
			timezone = sch.Timezone
		}
		if timezone == "" {
			timezone = "Europe/Amsterdam"
		}
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		loc = time.UTC
	}
	from, to, err := resolveDateRange(c.Query("from"), c.Query("to"), loc, a.now())
	if err != nil {
		writeError(c, http.StatusBadRequest, err.Error())
		return
	}
	rangeObj := gin.H{"from": from, "to": to, "timezone": timezone}
	if cfg == nil {
		c.JSON(http.StatusOK, gin.H{
			"config":      nil,
			"range":       rangeObj,
			"summary":     store.DashboardSummary{},
			"series":      []store.SeriesPoint{},
			"pair_series": []store.PairSeriesPoint{},
			"pairs":       []store.PairSummary{},
			"recent_runs": []store.Run{},
			"status":      a.dashboardStatus(nil, nil),
		})
		return
	}
	data, err := a.store.GetDashboard(ctx, *cfg, from, to)
	if err != nil {
		log.Printf("[api] dashboard data: %v", err)
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"config":      cfg,
		"range":       rangeObj,
		"summary":     data.Summary,
		"series":      data.Series,
		"pair_series": data.PairSeries,
		"pairs":       data.Pairs,
		"recent_runs": data.RecentRuns,
		"status":      a.dashboardStatus(cfg, data.RecentRuns),
	})
}

func (a *App) dashboardStatus(cfg *store.Config, recentRuns []store.Run) gin.H {
	status := gin.H{
		"google_api_configured": a.googleKeyConfigured,
		"last_run":              nil,
		"next_run":              nil,
	}
	if len(recentRuns) > 0 {
		status["last_run"] = recentRuns[0]
	}
	if cfg != nil && cfg.Enabled {
		if next, err := traffic.NextSlot(*cfg, a.now()); err == nil && next != nil {
			status["next_run"] = next
		}
	}
	return status
}

func (a *App) handlePlacesAutocomplete(c *gin.Context) {
	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		c.JSON(http.StatusOK, gin.H{"suggestions": []googleapi.PlaceSuggestion{}})
		return
	}
	suggestions, err := a.places.Autocomplete(c.Request.Context(), q)
	if errors.Is(err, googleapi.ErrGoogleKeyMissing) {
		writeError(c, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		log.Printf("[api] places autocomplete: %v", err)
		writeError(c, http.StatusBadGateway, err.Error())
		return
	}
	if suggestions == nil {
		suggestions = []googleapi.PlaceSuggestion{}
	}
	c.JSON(http.StatusOK, gin.H{"suggestions": suggestions})
}

func (a *App) handlePlacesDetails(c *gin.Context) {
	placeID := strings.TrimSpace(c.Query("place_id"))
	if placeID == "" {
		writeError(c, http.StatusBadRequest, "place_id is required")
		return
	}
	place, err := a.places.Details(c.Request.Context(), placeID)
	if errors.Is(err, googleapi.ErrGoogleKeyMissing) {
		writeError(c, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		log.Printf("[api] places details: %v", err)
		writeError(c, http.StatusBadGateway, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"place_id":  place.PlaceID,
		"label":     place.Label,
		"latitude":  place.Latitude,
		"longitude": place.Longitude,
	})
}
