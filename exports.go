package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"traffiqueu/internal/store"
)

func parseExportFilter(c *gin.Context) (store.ExportFilter, error) {
	var f store.ExportFilter
	if raw := strings.TrimSpace(c.Query("config_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return f, errors.New("invalid config_id")
		}
		f.ConfigID = id
	}
	f.Direction = strings.TrimSpace(c.Query("direction"))
	if f.Direction != "" && f.Direction != "morning" && f.Direction != "evening" {
		return f, errors.New("direction must be morning or evening")
	}
	f.Status = strings.TrimSpace(c.Query("status"))
	if f.Status != "" && f.Status != "ok" && f.Status != "failed" {
		return f, errors.New("status must be ok or failed")
	}
	f.FromDate = strings.TrimSpace(c.Query("from"))
	f.ToDate = strings.TrimSpace(c.Query("to"))
	const layout = "2006-01-02"
	var from, to time.Time
	var err error
	if f.FromDate != "" {
		from, err = time.Parse(layout, f.FromDate)
		if err != nil {
			return f, errors.New("from must use YYYY-MM-DD")
		}
	}
	if f.ToDate != "" {
		to, err = time.Parse(layout, f.ToDate)
		if err != nil {
			return f, errors.New("to must use YYYY-MM-DD")
		}
	}
	if f.FromDate != "" && f.ToDate != "" && from.After(to) {
		return f, errors.New("from must be on or before to")
	}
	originRaw := strings.TrimSpace(c.Query("origin_index"))
	destRaw := strings.TrimSpace(c.Query("destination_index"))
	if (originRaw == "") != (destRaw == "") {
		return f, errors.New("origin_index and destination_index must be provided together")
	}
	if originRaw != "" {
		origin, err := strconv.Atoi(originRaw)
		if err != nil || origin < 0 {
			return f, errors.New("origin_index must be a non-negative integer")
		}
		dest, err := strconv.Atoi(destRaw)
		if err != nil || dest < 0 {
			return f, errors.New("destination_index must be a non-negative integer")
		}
		f.OriginIndex = &origin
		f.DestinationIndex = &dest
	}
	return f, nil
}

func (a *App) handleExportRaw(c *gin.Context) {
	filter, err := parseExportFilter(c)
	if err != nil {
		writeError(c, http.StatusBadRequest, err.Error())
		return
	}
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", `attachment; filename="traffiqueu-raw.csv"`)
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	w := csv.NewWriter(c.Writer)
	_ = w.Write([]string{"timestamp", "config_id", "config_name", "direction", "origin", "destination", "duration_seconds", "distance_meters", "status", "error"})
	err = a.store.ForEachRawRow(c.Request.Context(), filter, func(r store.RawRow) error {
		duration, distance := "", ""
		if r.DurationSecond != nil {
			duration = strconv.Itoa(*r.DurationSecond)
		}
		if r.DistanceMeter != nil {
			distance = strconv.Itoa(*r.DistanceMeter)
		}
		return w.Write([]string{
			r.ScheduledAt, strconv.FormatInt(r.ConfigID, 10), r.ConfigName, r.Direction,
			r.Origin, r.Destination, duration, distance, r.Status, r.Error,
		})
	})
	if err != nil {
		log.Printf("[export] raw CSV: %v", err)
	}
	w.Flush()
}

func (a *App) handleExportSummary(c *gin.Context) {
	filter, err := parseExportFilter(c)
	if err != nil {
		writeError(c, http.StatusBadRequest, err.Error())
		return
	}
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", `attachment; filename="traffiqueu-summary.csv"`)
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	w := csv.NewWriter(c.Writer)
	_ = w.Write([]string{"config_id", "config_name", "date", "direction", "origin", "destination", "measurements", "ok_count", "failed_count", "avg_duration_seconds", "min_duration_seconds", "max_duration_seconds", "avg_distance_meters"})
	err = a.store.ForEachSummaryRow(c.Request.Context(), filter, func(r store.SummaryRow) error {
		return w.Write([]string{
			strconv.FormatInt(r.ConfigID, 10), r.ConfigName, r.Date, r.Direction, r.Origin, r.Destination,
			strconv.Itoa(r.Measurements), strconv.Itoa(r.OKCount), strconv.Itoa(r.FailedCount),
			formatFloatPtr(r.AvgDurationSeconds), formatIntPtr(r.MinDurationSeconds), formatIntPtr(r.MaxDurationSeconds),
			formatFloatPtr(r.AvgDistanceMeters),
		})
	})
	if err != nil {
		log.Printf("[export] summary CSV: %v", err)
	}
	w.Flush()
}

func formatIntPtr(v *int) string {
	if v == nil {
		return ""
	}
	return strconv.Itoa(*v)
}

func formatFloatPtr(v *float64) string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf("%.1f", *v)
}
