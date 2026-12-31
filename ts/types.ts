export interface Place {
    place_id: string;
    label: string;
    latitude: number;
    longitude: number;
}

export interface PlaceSuggestion {
    place_id: string;
    label: string;
    secondary: string;
}

export type Direction = 'morning' | 'evening';

export type RunStatus = 'running' | 'ok' | 'partial' | 'failed';

export interface Config {
    id: number;
    name: string;
    enabled: boolean;
    timezone: string;
    morning_start: string;
    morning_end: string;
    evening_start: string;
    evening_end: string;
    interval_minutes: number;
    origins: Place[];
    destinations: Place[];
    created_at: string;
    updated_at: string;
}

export interface Settings {
    morning_start: string;
    morning_end: string;
    evening_start: string;
    evening_end: string;
    interval_minutes: number;
    timezone: string;
}

export interface DashboardSummary {
    total_measurements: number;
    ok_measurements: number;
    failed_measurements: number;
    avg_morning_seconds: number | null;
    avg_evening_seconds: number | null;
}

export interface SeriesPoint {
    date: string;
    direction: Direction;
    avg_duration_seconds: number | null;
    ok_count: number;
    failed_count: number;
}

export interface PairSeriesPoint extends SeriesPoint {
    origin_index: number;
    destination_index: number;
}

export interface PairAggregate {
    avg_duration_seconds: number | null;
    ok_count: number;
    failed_count: number;
}

export interface PairSummary {
    origin_index: number;
    destination_index: number;
    origin_label: string;
    destination_label: string;
    morning: PairAggregate;
    evening: PairAggregate;
}

export type RunTrigger = 'manual' | 'schedule';

export interface Run {
    id: number;
    direction: Direction;
    scheduled_at: string;
    status: RunStatus;
    error: string | null;
    started_at: string | null;
    finished_at: string | null;
    trigger?: RunTrigger;
}

export interface RunNowResponse {
    runs: Run[];
}

export interface NextRun {
    direction: Direction;
    local_date: string;
    scheduled_at: string;
}

export interface DashboardStatus {
    google_api_configured: boolean;
    last_run: Run | null;
    next_run: NextRun | null;
}

export interface DashboardRange {
    from: string;
    to: string;
    timezone: string;
}

export interface DashboardData {
    config: Config | null;
    range: DashboardRange;
    summary: DashboardSummary;
    series: SeriesPoint[];
    pair_series: PairSeriesPoint[];
    pairs: PairSummary[];
    recent_runs: Run[];
    status?: DashboardStatus;
}
