package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Config struct {
	Device         string
	Interval       time.Duration
	ThresholdLow   int64
	ThresholdMid   int64
	ThresholdHigh  int64
	DailyCommitHH  int
	DailyCommitMM  int
	DBPath         string
	ListenAddr     string
}

type CriticalEvent struct {
	DetectedAt string `json:"detected_at"`
	PrevGB     int64  `json:"prev_gb"`
	CurrGB     int64  `json:"curr_gb"`
	DeltaGB    int64  `json:"delta_gb"`
	Level      string `json:"level"` // "low" | "medium" | "high"
}

type State struct {
	mu           sync.RWMutex
	LastSampleAt time.Time
	CurrentTLCGB int64
	CurrentSLCGB int64
	PrevTLCGB    int64
	HasPrev      bool
	Delta10mGB   int64
	CurrentLevel string // "none" | "low" | "medium" | "high"
	TodayDate    string
	TodayFromGB  int64
	EventsRAM    []CriticalEvent
}

type DailyRecord struct {
	Date   string `json:"date"`
	FromGB int64  `json:"from_gb"`
	ToGB   int64  `json:"to_gb"`
}

func loadConfig() Config {
	loc := time.Local
	_ = loc
	return Config{
		Device:        getEnv("SSD_DEVICE", "/dev/sda"),
		Interval:      time.Duration(getEnvInt("POLL_INTERVAL_MINUTES", 10)) * time.Minute,
		ThresholdLow:  int64(getEnvInt("WARN_GB_10M", 10)),
		ThresholdMid:  int64(getEnvInt("HIGH_GB_10M", 30)),
		ThresholdHigh: int64(getEnvInt("CRIT_GB_10M", 50)),
		DailyCommitHH: getEnvInt("DAILY_COMMIT_HOUR", 23),
		DailyCommitMM: getEnvInt("DAILY_COMMIT_MINUTE", 50),
		DBPath:        getEnv("SQLITE_PATH", "./data/tbw_daily.sqlite"),
		ListenAddr:    getEnv("LISTEN_ADDR", ":49001"),
	}
}

func getEnv(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func getEnvInt(k string, def int) int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func readSMART(ctx context.Context, dev string) (tlc int64, slc int64, err error) {
	// smartctl sering keluar dengan exit code bitmask non-zero walau atribut terbaca,
	// jadi pakai CombinedOutput dan cek hasil parsing angka.
	cmd := exec.CommandContext(ctx, "smartctl", "-A", dev)
	out, execErr := cmd.CombinedOutput()
	text := string(out)

	reTLC := regexp.MustCompile(`(?m)^\s*\d+\s+NAND_GB_Written_TLC\s+\S+\s+\S+\s+\S+\s+\S+\s+\S+\s+\S+\s+(\d+)`)
	reSLC := regexp.MustCompile(`(?m)^\s*\d+\s+NAND_GB_Written_SLC\s+\S+\s+\S+\s+\S+\s+\S+\s+\S+\s+\S+\s+(\d+)`)

	mTLC := reTLC.FindStringSubmatch(text)
	if len(mTLC) < 2 {
		return 0, 0, fmt.Errorf("gagal parse NAND_GB_Written_TLC: %v", execErr)
	}
	tlc, err = strconv.ParseInt(mTLC[1], 10, 64)
	if err != nil {
		return 0, 0, err
	}

	mSLC := reSLC.FindStringSubmatch(text)
	if len(mSLC) >= 2 {
		slc, _ = strconv.ParseInt(mSLC[1], 10, 64)
	}
	return tlc, slc, nil
}

func classifyLevel(delta int64, cfg Config) string {
	switch {
	case delta >= cfg.ThresholdHigh:
		return "high"
	case delta >= cfg.ThresholdMid:
		return "medium"
	case delta >= cfg.ThresholdLow:
		return "low"
	default:
		return "none"
	}
}

func (s *State) recordSample(now time.Time, tlc, slc int64, cfg Config) {
	s.mu.Lock()
	defer s.mu.Unlock()

	today := now.Format("2006-01-02")
	if s.TodayDate != today {
		s.TodayDate = today
		s.TodayFromGB = tlc
	}

	var delta int64
	if s.HasPrev {
		delta = tlc - s.PrevTLCGB
		if delta < 0 {
			delta = 0
		}
	}

	level := classifyLevel(delta, cfg)
	if level != "none" {
		ev := CriticalEvent{
			DetectedAt: now.Format("15:04"),
			PrevGB:     s.PrevTLCGB,
			CurrGB:     tlc,
			DeltaGB:    delta,
			Level:      level,
		}
		s.EventsRAM = append(s.EventsRAM, ev)
		if len(s.EventsRAM) > 50 {
			s.EventsRAM = s.EventsRAM[len(s.EventsRAM)-50:]
		}
	}

	s.LastSampleAt = now
	s.CurrentTLCGB = tlc
	s.CurrentSLCGB = slc
	s.PrevTLCGB = tlc
	s.HasPrev = true
	s.Delta10mGB = delta
	s.CurrentLevel = level
}

func initDB(path string) (*sql.DB, error) {
	if err := os.MkdirAll(strings.TrimSuffix(path, "/"+getBase(path)), 0o755); err != nil && !strings.Contains(path, "/") {
		// abaikan jika path di root kerja
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS daily_tbw (
			date TEXT PRIMARY KEY,
			from_gb INTEGER NOT NULL,
			to_gb INTEGER NOT NULL
		);
	`)
	return db, err
}

func getBase(p string) string {
	idx := strings.LastIndex(p, "/")
	if idx == -1 {
		return p
	}
	return p[idx+1:]
}

func upsertDaily(db *sql.DB, date string, fromGB, toGB int64) error {
	_, err := db.Exec(`
		INSERT INTO daily_tbw (date, from_gb, to_gb)
		VALUES (?, ?, ?)
		ON CONFLICT(date) DO UPDATE SET
			from_gb = excluded.from_gb,
			to_gb = excluded.to_gb;
	`, date, fromGB, toGB)
	return err
}

func listDaily(db *sql.DB, limit int) ([]DailyRecord, error) {
	rows, err := db.Query(`SELECT date, from_gb, to_gb FROM daily_tbw ORDER BY date DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var res []DailyRecord
	for rows.Next() {
		var r DailyRecord
		if err := rows.Scan(&r.Date, &r.FromGB, &r.ToGB); err != nil {
			return nil, err
		}
		res = append(res, r)
	}
	return res, rows.Err()
}

func main() {
	cfg := loadConfig()
	if err := os.MkdirAll("data", 0o755); err != nil {
		log.Fatal(err)
	}
	db, err := initDB(cfg.DBPath)
	if err != nil {
		log.Fatalf("init sqlite error: %v", err)
	}
	defer db.Close()

	state := &State{
		TodayDate: time.Now().Format("2006-01-02"),
	}

	runSample := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		tlc, slc, err := readSMART(ctx, cfg.Device)
		if err != nil {
			log.Printf("[collector] error: %v", err)
			return
		}
		state.recordSample(time.Now(), tlc, slc, cfg)
	}

	commitToday := func(overrideDate string) (DailyRecord, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		tlc, _, err := readSMART(ctx, cfg.Device)
		if err != nil {
			return DailyRecord{}, err
		}

		state.mu.Lock()
		dateStr := time.Now().Format("2006-01-02")
		if overrideDate != "" {
			dateStr = overrideDate
		}
		fromGB := state.TodayFromGB
		if fromGB == 0 && state.TodayDate != dateStr {
			fromGB = tlc
		}
		if state.TodayDate == dateStr && state.TodayFromGB > 0 {
			fromGB = state.TodayFromGB
		} else if fromGB == 0 {
			fromGB = tlc
		}
		state.mu.Unlock()

		if err := upsertDaily(db, dateStr, fromGB, tlc); err != nil {
			return DailyRecord{}, err
		}
		return DailyRecord{Date: dateStr, FromGB: fromGB, ToGB: tlc}, nil
	}

	// Sample awal saat start
	runSample()

	// Ticker sampling tiap N menit (di RAM)
	go func() {
		ticker := time.NewTicker(cfg.Interval)
		defer ticker.Stop()
		for range ticker.C {
			runSample()
		}
	}()

	// Scheduler harian ke SQLite (default 23:50)
	go func() {
		for {
			now := time.Now()
			target := time.Date(now.Year(), now.Month(), now.Day(), cfg.DailyCommitHH, cfg.DailyCommitMM, 0, 0, now.Location())
			if !now.Before(target) {
				target = target.Add(24 * time.Hour)
			}
			time.Sleep(time.Until(target))
			rec, err := commitToday("")
			if err != nil {
				log.Printf("[daily-commit] error: %v", err)
			} else {
				log.Printf("[daily-commit] saved %s: %d -> %d", rec.Date, rec.FromGB, rec.ToGB)
			}
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":           "ok",
			"device":           cfg.Device,
			"interval_minutes": int(cfg.Interval.Minutes()),
			"thresholds_gb": map[string]int64{
				"low":    cfg.ThresholdLow,
				"medium": cfg.ThresholdMid,
				"high":   cfg.ThresholdHigh,
			},
			"daily_commit": fmt.Sprintf("%02d:%02d", cfg.DailyCommitHH, cfg.DailyCommitMM),
		})
	})

	mux.HandleFunc("/api/v1/live", func(w http.ResponseWriter, r *http.Request) {
		state.mu.RLock()
		evs := make([]CriticalEvent, len(state.EventsRAM))
		copy(evs, state.EventsRAM)
		payload := map[string]any{
			"sampled_at":     state.LastSampleAt.Format(time.RFC3339),
			"tlc_gb":         state.CurrentTLCGB,
			"slc_gb":         state.CurrentSLCGB,
			"delta_10m_gb":   state.Delta10mGB,
			"current_level":  state.CurrentLevel,
			"today_from_gb":  state.TodayFromGB,
			"events_in_ram":  evs,
		}
		state.mu.RUnlock()
		writeJSON(w, http.StatusOK, payload)
	})

	mux.HandleFunc("/api/v1/daily", func(w http.ResponseWriter, r *http.Request) {
		limit := 30
		if q := r.URL.Query().Get("limit"); q != "" {
			if n, err := strconv.Atoi(q); err == nil && n > 0 && n <= 365 {
				limit = n
			}
		}
		items, err := listDaily(db, limit)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if items == nil {
			items = []DailyRecord{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	mux.HandleFunc("/api/v1/daily/commit", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST only"})
			return
		}
		var body struct {
			Date string `json:"date"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		rec, err := commitToday(body.Date)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"committed": true,
			"record":    rec,
		})
	})

	log.Printf("listening on %s (device=%s)", cfg.ListenAddr, cfg.Device)
	if err := http.ListenAndServe(cfg.ListenAddr, withCORS(mux)); err != nil {
		log.Fatal(err)
	}
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
