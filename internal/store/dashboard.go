package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// DashboardSummary aggregates the selected range.
type DashboardSummary struct {
	TotalMeasurements  int      `json:"total_measurements"`
	OKMeasurements     int      `json:"ok_measurements"`
	FailedMeasurements int      `json:"failed_measurements"`
	AvgMorningSeconds  *float64 `json:"avg_morning_seconds"`
	AvgEveningSeconds  *float64 `json:"avg_evening_seconds"`
}

// SeriesPoint is one daily average for the main dashboard chart.
type SeriesPoint struct {
	Date               string   `json:"date"`
	Direction          string   `json:"direction"`
	AvgDurationSeconds *float64 `json:"avg_duration_seconds"`
	OKCount            int      `json:"ok_count"`
	FailedCount        int      `json:"failed_count"`
}

// PairSeriesPoint is one daily average for a specific origin/destination pair.
type PairSeriesPoint struct {
	OriginIndex        int      `json:"origin_index"`
	DestinationIndex   int      `json:"destination_index"`
	Direction          string   `json:"direction"`
	Date               string   `json:"date"`
	AvgDurationSeconds *float64 `json:"avg_duration_seconds"`
	OKCount            int      `json:"ok_count"`
	FailedCount        int      `json:"failed_count"`
}

// PairDirectionSummary summarizes one direction for a pair over the range.
type PairDirectionSummary struct {
	AvgDurationSeconds *float64 `json:"avg_duration_seconds"`
	OKCount            int      `json:"ok_count"`
	FailedCount        int      `json:"failed_count"`
}

// PairSummary combines morning and evening statistics for a canonical pair.
type PairSummary struct {
	OriginIndex      int                  `json:"origin_index"`
	DestinationIndex int                  `json:"destination_index"`
	OriginLabel      string               `json:"origin_label"`
	DestinationLabel string               `json:"destination_label"`
	Morning          PairDirectionSummary `json:"morning"`
	Evening          PairDirectionSummary `json:"evening"`
}

// DashboardData is the complete dashboard payload for one config and date range.
type DashboardData struct {
	Summary    DashboardSummary  `json:"summary"`
	Series     []SeriesPoint     `json:"series"`
	PairSeries []PairSeriesPoint `json:"pair_series"`
	Pairs      []PairSummary     `json:"pairs"`
	RecentRuns []Run             `json:"recent_runs"`
}

type pairKey struct {
	origin int
	dest   int
}

// GetDashboard computes aggregated values without loading raw measurement rows.
func (s *Store) GetDashboard(ctx context.Context, cfg Config, fromDate, toDate string) (DashboardData, error) {
	data := DashboardData{
		Series:     []SeriesPoint{},
		PairSeries: []PairSeriesPoint{},
		Pairs:      []PairSummary{},
	}
	// Summary.
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.direction,
		       COUNT(m.id),
		       COALESCE(SUM(CASE WHEN m.status = 'ok' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN m.status = 'failed' THEN 1 ELSE 0 END), 0),
		       AVG(CASE WHEN m.status = 'ok' AND m.duration_seconds IS NOT NULL THEN m.duration_seconds END)
		FROM measurements m
		JOIN runs r ON r.id = m.run_id
		WHERE r.config_id = ? AND r.local_date >= ? AND r.local_date <= ?
		GROUP BY r.direction`, cfg.ID, fromDate, toDate)
	if err != nil {
		return data, err
	}
	for rows.Next() {
		var direction string
		var total, ok, failed int
		var avg sql.NullFloat64
		if err := rows.Scan(&direction, &total, &ok, &failed, &avg); err != nil {
			rows.Close()
			return data, err
		}
		data.Summary.TotalMeasurements += total
		data.Summary.OKMeasurements += ok
		data.Summary.FailedMeasurements += failed
		if avg.Valid {
			v := avg.Float64
			if direction == "morning" {
				data.Summary.AvgMorningSeconds = &v
			} else if direction == "evening" {
				data.Summary.AvgEveningSeconds = &v
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return data, err
	}
	rows.Close()

	// Daily series.
	rows, err = s.db.QueryContext(ctx, `
		SELECT r.local_date, r.direction,
		       COALESCE(SUM(CASE WHEN m.status = 'ok' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN m.status = 'failed' THEN 1 ELSE 0 END), 0),
		       AVG(CASE WHEN m.status = 'ok' AND m.duration_seconds IS NOT NULL THEN m.duration_seconds END)
		FROM measurements m
		JOIN runs r ON r.id = m.run_id
		WHERE r.config_id = ? AND r.local_date >= ? AND r.local_date <= ?
		GROUP BY r.local_date, r.direction
		ORDER BY r.local_date, r.direction`, cfg.ID, fromDate, toDate)
	if err != nil {
		return data, err
	}
	for rows.Next() {
		var p SeriesPoint
		var avg sql.NullFloat64
		if err := rows.Scan(&p.Date, &p.Direction, &p.OKCount, &p.FailedCount, &avg); err != nil {
			rows.Close()
			return data, err
		}
		if avg.Valid {
			v := avg.Float64
			p.AvgDurationSeconds = &v
		}
		data.Series = append(data.Series, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return data, err
	}
	rows.Close()

	// Per-pair daily series.
	rows, err = s.db.QueryContext(ctx, `
		SELECT m.origin_index, m.destination_index, r.local_date, r.direction,
		       COALESCE(SUM(CASE WHEN m.status = 'ok' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN m.status = 'failed' THEN 1 ELSE 0 END), 0),
		       AVG(CASE WHEN m.status = 'ok' AND m.duration_seconds IS NOT NULL THEN m.duration_seconds END)
		FROM measurements m
		JOIN runs r ON r.id = m.run_id
		WHERE r.config_id = ? AND r.local_date >= ? AND r.local_date <= ?
		GROUP BY m.origin_index, m.destination_index, r.local_date, r.direction
		ORDER BY m.origin_index, m.destination_index, r.local_date, r.direction`, cfg.ID, fromDate, toDate)
	if err != nil {
		return data, err
	}
	for rows.Next() {
		var p PairSeriesPoint
		var avg sql.NullFloat64
		if err := rows.Scan(&p.OriginIndex, &p.DestinationIndex, &p.Date, &p.Direction, &p.OKCount, &p.FailedCount, &avg); err != nil {
			rows.Close()
			return data, err
		}
		if avg.Valid {
			v := avg.Float64
			p.AvgDurationSeconds = &v
		}
		data.PairSeries = append(data.PairSeries, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return data, err
	}
	rows.Close()

	// Pair summaries, preserving the config's canonical origin → destination meaning.
	rows, err = s.db.QueryContext(ctx, `
		SELECT m.origin_index, m.destination_index, r.direction,
		       COALESCE(SUM(CASE WHEN m.status = 'ok' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN m.status = 'failed' THEN 1 ELSE 0 END), 0),
		       AVG(CASE WHEN m.status = 'ok' AND m.duration_seconds IS NOT NULL THEN m.duration_seconds END)
		FROM measurements m
		JOIN runs r ON r.id = m.run_id
		WHERE r.config_id = ? AND r.local_date >= ? AND r.local_date <= ?
		GROUP BY m.origin_index, m.destination_index, r.direction
		ORDER BY m.origin_index, m.destination_index, r.direction`, cfg.ID, fromDate, toDate)
	if err != nil {
		return data, err
	}
	pairs := map[pairKey]*PairSummary{}
	order := []pairKey{}
	for rows.Next() {
		var oi, di, ok, failed int
		var direction string
		var avg sql.NullFloat64
		if err := rows.Scan(&oi, &di, &direction, &ok, &failed, &avg); err != nil {
			rows.Close()
			return data, err
		}
		key := pairKey{oi, di}
		p, exists := pairs[key]
		if !exists {
			p = &PairSummary{OriginIndex: oi, DestinationIndex: di}
			pairs[key] = p
			order = append(order, key)
		}
		var avgPtr *float64
		if avg.Valid {
			v := avg.Float64
			avgPtr = &v
		}
		if direction == "morning" {
			p.Morning = PairDirectionSummary{AvgDurationSeconds: avgPtr, OKCount: ok, FailedCount: failed}
		} else {
			p.Evening = PairDirectionSummary{AvgDurationSeconds: avgPtr, OKCount: ok, FailedCount: failed}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return data, err
	}
	rows.Close()
	for _, key := range order {
		p := pairs[key]
		if key.origin >= 0 && key.origin < len(cfg.Origins) {
			p.OriginLabel = cfg.Origins[key.origin].Label
		} else {
			p.OriginLabel = fmt.Sprintf("Origin %d", key.origin+1)
		}
		if key.dest >= 0 && key.dest < len(cfg.Destinations) {
			p.DestinationLabel = cfg.Destinations[key.dest].Label
		} else {
			p.DestinationLabel = fmt.Sprintf("Destination %d", key.dest+1)
		}
		data.Pairs = append(data.Pairs, *p)
	}

	recent, err := s.RecentRuns(ctx, cfg.ID, 20)
	if err != nil {
		return data, err
	}
	data.RecentRuns = recent
	return data, nil
}

// ExportFilter selects rows for CSV exports.
type ExportFilter struct {
	ConfigID         int64
	Direction        string
	FromDate         string
	ToDate           string
	Status           string
	OriginIndex      *int
	DestinationIndex *int
}

// RawRow is one measurement cell joined with its run/config/place labels.
type RawRow struct {
	ScheduledAt    string
	ConfigID       int64
	ConfigName     string
	Direction      string
	Origin         string
	Destination    string
	DurationSecond *int
	DistanceMeter  *int
	Status         string
	Error          string
}

// ForEachRawRow streams raw measurement rows matching filter.
func (s *Store) ForEachRawRow(ctx context.Context, f ExportFilter, fn func(RawRow) error) error {
	var where []string
	var args []any
	where = append(where, "1=1")
	if f.ConfigID > 0 {
		where = append(where, "r.config_id = ?")
		args = append(args, f.ConfigID)
	}
	if f.Direction != "" {
		where = append(where, "r.direction = ?")
		args = append(args, f.Direction)
	}
	if f.FromDate != "" {
		where = append(where, "r.local_date >= ?")
		args = append(args, f.FromDate)
	}
	if f.ToDate != "" {
		where = append(where, "r.local_date <= ?")
		args = append(args, f.ToDate)
	}
	if f.Status != "" {
		where = append(where, "m.status = ?")
		args = append(args, f.Status)
	}
	if f.OriginIndex != nil {
		where = append(where, "m.origin_index = ?")
		args = append(args, *f.OriginIndex)
	}
	if f.DestinationIndex != nil {
		where = append(where, "m.destination_index = ?")
		args = append(args, *f.DestinationIndex)
	}
	query := `
		SELECT r.scheduled_at, c.id, c.name, r.direction, po.label, pd.label,
		       m.duration_seconds, m.distance_meters, m.status, m.error
		FROM measurements m
		JOIN runs r ON r.id = m.run_id
		JOIN configs c ON c.id = r.config_id
		JOIN places po ON po.id = m.origin_place_ref
		JOIN places pd ON pd.id = m.destination_place_ref
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY r.scheduled_at, r.config_id, r.direction, m.origin_index, m.destination_index`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var row RawRow
		var duration, distance sql.NullInt64
		if err := rows.Scan(&row.ScheduledAt, &row.ConfigID, &row.ConfigName, &row.Direction,
			&row.Origin, &row.Destination, &duration, &distance, &row.Status, &row.Error); err != nil {
			return err
		}
		if duration.Valid {
			v := int(duration.Int64)
			row.DurationSecond = &v
		}
		if distance.Valid {
			v := int(distance.Int64)
			row.DistanceMeter = &v
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return rows.Err()
}

// SummaryRow is an aggregated daily/pair row for the summary export.
type SummaryRow struct {
	ConfigID           int64
	ConfigName         string
	Date               string
	Direction          string
	Origin             string
	Destination        string
	Measurements       int
	OKCount            int
	FailedCount        int
	AvgDurationSeconds *float64
	MinDurationSeconds *int
	MaxDurationSeconds *int
	AvgDistanceMeters  *float64
}

// ForEachSummaryRow streams aggregated daily/direction/pair rows matching filter.
func (s *Store) ForEachSummaryRow(ctx context.Context, f ExportFilter, fn func(SummaryRow) error) error {
	var where []string
	var args []any
	where = append(where, "1=1")
	if f.ConfigID > 0 {
		where = append(where, "r.config_id = ?")
		args = append(args, f.ConfigID)
	}
	if f.Direction != "" {
		where = append(where, "r.direction = ?")
		args = append(args, f.Direction)
	}
	if f.FromDate != "" {
		where = append(where, "r.local_date >= ?")
		args = append(args, f.FromDate)
	}
	if f.ToDate != "" {
		where = append(where, "r.local_date <= ?")
		args = append(args, f.ToDate)
	}
	if f.OriginIndex != nil {
		where = append(where, "m.origin_index = ?")
		args = append(args, *f.OriginIndex)
	}
	if f.DestinationIndex != nil {
		where = append(where, "m.destination_index = ?")
		args = append(args, *f.DestinationIndex)
	}
	query := `
		SELECT c.id, c.name, r.local_date, r.direction, po.label, pd.label,
		       COUNT(m.id),
		       COALESCE(SUM(CASE WHEN m.status = 'ok' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN m.status = 'failed' THEN 1 ELSE 0 END), 0),
		       AVG(CASE WHEN m.status = 'ok' AND m.duration_seconds IS NOT NULL THEN m.duration_seconds END),
		       MIN(CASE WHEN m.status = 'ok' AND m.duration_seconds IS NOT NULL THEN m.duration_seconds END),
		       MAX(CASE WHEN m.status = 'ok' AND m.duration_seconds IS NOT NULL THEN m.duration_seconds END),
		       AVG(CASE WHEN m.status = 'ok' AND m.distance_meters IS NOT NULL THEN m.distance_meters END)
		FROM measurements m
		JOIN runs r ON r.id = m.run_id
		JOIN configs c ON c.id = r.config_id
		JOIN places po ON po.id = m.origin_place_ref
		JOIN places pd ON pd.id = m.destination_place_ref
		WHERE ` + strings.Join(where, " AND ") + `
		GROUP BY c.id, c.name, r.local_date, r.direction, po.id, pd.id, po.label, pd.label
		ORDER BY r.local_date, c.id, r.direction, po.label, pd.label`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var row SummaryRow
		var avgDur, avgDist sql.NullFloat64
		var minDur, maxDur sql.NullInt64
		if err := rows.Scan(&row.ConfigID, &row.ConfigName, &row.Date, &row.Direction, &row.Origin, &row.Destination,
			&row.Measurements, &row.OKCount, &row.FailedCount, &avgDur, &minDur, &maxDur, &avgDist); err != nil {
			return err
		}
		if avgDur.Valid {
			v := avgDur.Float64
			row.AvgDurationSeconds = &v
		}
		if minDur.Valid {
			v := int(minDur.Int64)
			row.MinDurationSeconds = &v
		}
		if maxDur.Valid {
			v := int(maxDur.Int64)
			row.MaxDurationSeconds = &v
		}
		if avgDist.Valid {
			v := avgDist.Float64
			row.AvgDistanceMeters = &v
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return rows.Err()
}
