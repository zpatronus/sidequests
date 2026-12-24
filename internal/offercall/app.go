package offercall

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

//go:embed web
var assets embed.FS

const (
	saves           = "sidequests_offer_call_saves"
	maxSave         = 256 << 10
	saveRetention   = 30 * 24 * time.Hour
	cleanupInterval = 2 * time.Hour
)

var (
	browserID = regexp.MustCompile("^[0-9a-f]{64}$")
	shareID   = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
)

type store struct {
	base   string
	key    string
	client *http.Client
}

func Handler(ctx context.Context, projectURL, key string) http.Handler {
	return newHandler(ctx, projectURL, key, &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	})
}

func newHandler(ctx context.Context, projectURL, key string, client *http.Client) http.Handler {
	db := store{base: strings.TrimRight(projectURL, "/") + "/rest/v1/", key: key, client: client}
	u, err := url.Parse(projectURL)
	configured := err == nil && u.Host != "" && u.Scheme == "https" &&
		u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Path == "" || u.Path == "/") && key != ""
	if configured && ctx.Done() != nil {
		cleanup := db
		cleanupClient := *client
		cleanupClient.Timeout = 30 * time.Second
		cleanup.client = &cleanupClient
		go cleanup.cleanExpiredSaves(ctx)
	}
	mux := http.NewServeMux()
	api := http.NewServeMux()
	api.HandleFunc("PUT /api/save", db.save)
	api.HandleFunc("POST /api/share", db.createShare)
	api.HandleFunc("GET /api/share/{id}", db.readShare)
	mux.Handle("/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !configured {
			http.Error(w, "Cloud storage unavailable", http.StatusServiceUnavailable)
			return
		}
		api.ServeHTTP(w, r)
	}))
	files, _ := fs.Sub(assets, "web")
	static := http.FileServer(http.FS(files))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".test.mjs") || (strings.HasSuffix(r.URL.Path, "/") && r.URL.Path != "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Robots-Tag", "noindex")
		w.Header().Set("X-Frame-Options", "DENY")
		mux.ServeHTTP(w, r)
	})
}

func (db store) cleanExpiredSaves(ctx context.Context) {
	ticker := time.NewTicker(cleanupInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := db.deleteExpiredSaves(ctx, time.Now()); err != nil && ctx.Err() == nil {
			log.Printf("offer-call cleanup: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (db store) deleteExpiredSaves(ctx context.Context, now time.Time) error {
	cutoff := now.Add(-saveRetention).UTC().Format(time.RFC3339Nano)
	query := url.Values{
		"updated_at": {"lt." + cutoff},
		"or":         {"(last_shared_at.is.null,last_shared_at.lt." + cutoff + ")"},
	}
	return db.request(ctx, http.MethodDelete, saves, query, nil, "return=minimal", nil)
}

func (db store) request(ctx context.Context, method, table string, query url.Values, data any, prefer string, result any) error {
	// Only return controlled diagnostics. Transport errors can contain share URLs.
	start := time.Now()
	failure := func(reason string) error {
		return fmt.Errorf("%s %s elapsed=%s", method, reason, time.Since(start).Round(time.Millisecond))
	}
	var body io.Reader
	if data != nil {
		payload, err := json.Marshal(data)
		if err != nil {
			return failure("encode_failed")
		}
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, db.base+table+"?"+query.Encode(), body)
	if err != nil {
		return failure("invalid_request")
	}
	req.Header.Set("apikey", db.key)
	if strings.HasPrefix(db.key, "eyJ") {
		req.Header.Set("Authorization", "Bearer "+db.key)
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if prefer != "" {
		req.Header.Set("Prefer", prefer)
	}
	var stage atomic.Value
	stage.Store("connect")
	trace := &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { stage.Store("write_request") },
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				stage.Store("wait_response")
			}
		},
		GotFirstResponseByte: func() { stage.Store("read_headers") },
	}
	resp, err := db.client.Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if err != nil {
		reason := "transport_error"
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
			reason = "caller_canceled"
		case errors.Is(err, context.DeadlineExceeded):
			reason = "timeout"
		case errors.Is(err, context.Canceled):
			reason = "canceled"
		}
		return failure(fmt.Sprintf("%s stage=%s", reason, stage.Load()))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return failure(fmt.Sprintf("HTTP %d", resp.StatusCode))
	}
	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			return failure("response_read_failed")
		}
	}
	return nil
}

func owner(w http.ResponseWriter, r *http.Request) string {
	id, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !browserID.MatchString(id) {
		http.Error(w, "Invalid browser credential", http.StatusUnauthorized)
		return ""
	}
	digest := sha256.Sum256([]byte(id))
	return hex.EncodeToString(digest[:])
}

func (db store) save(w http.ResponseWriter, r *http.Request) {
	id := owner(w, r)
	if id == "" {
		return
	}
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxSave))
	if err != nil {
		http.Error(w, fmt.Sprintf("Could not read save (limit %d KiB)", maxSave>>10), http.StatusRequestEntityTooLarge)
		return
	}
	var shape struct {
		Offers    json.RawMessage              `json:"offers"`
		CityCosts map[string]map[string]string `json:"cityCosts"`
	}
	if err := json.Unmarshal(payload, &shape); err != nil || len(shape.Offers) < 2 || shape.Offers[0] != '[' {
		http.Error(w, "Invalid save", http.StatusBadRequest)
		return
	}
	err = db.request(r.Context(), http.MethodPost, saves, url.Values{"on_conflict": {"browser_id"}, "columns": {"browser_id,save"}},
		map[string]any{"browser_id": id, "save": json.RawMessage(payload)}, "resolution=merge-duplicates,return=minimal", nil)
	if err != nil {
		storageError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (db store) createShare(w http.ResponseWriter, r *http.Request) {
	id := owner(w, r)
	if id == "" {
		return
	}
	var rows []struct {
		UUID string `json:"uuid"`
	}
	query := url.Values{"browser_id": {"eq." + id}, "select": {"uuid"}}
	err := db.request(r.Context(), http.MethodGet, saves, query, nil, "", &rows)
	if err != nil || len(rows) != 1 {
		storageError(w, err)
		return
	}
	writeJSON(w, rows[0])
}

func (db store) readShare(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !shareID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	var rows []struct {
		Save json.RawMessage `json:"save"`
	}
	query := url.Values{"uuid": {"eq." + id}, "select": {"save"}}
	// The same update that records the visit returns the snapshot, so cleanup
	// cannot remove the save between the read and the visit update.
	err := db.request(r.Context(), http.MethodPatch, saves, query,
		map[string]time.Time{"last_shared_at": time.Now().UTC()}, "return=representation", &rows)
	if err != nil {
		storageError(w, err)
		return
	}
	if len(rows) != 1 || len(rows[0].Save) == 0 {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, rows[0].Save)
}

func storageError(w http.ResponseWriter, err error) {
	if err != nil {
		log.Printf("offer-call storage: %v", err)
	}
	http.Error(w, "Cloud storage unavailable", http.StatusBadGateway)
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(value)
}
