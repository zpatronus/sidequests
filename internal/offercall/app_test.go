package offercall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type testTransport func(http.ResponseWriter, *http.Request)

func (transport testTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	transport(w, r)
	return w.Result(), nil
}

func TestShareReadsLatestSaveWithoutOwnerCredential(t *testing.T) {
	const uuid = "b35d67a7-61ec-4a0f-a673-fbd8079f2274"
	ownerID := strings.Repeat("ab", 32)
	var snapshot json.RawMessage
	supabase := testTransport(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("apikey") != "sb_secret_test" {
			t.Error("missing server API key")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /rest/v1/" + saves:
			if r.URL.Query().Get("columns") != "browser_id,save" {
				t.Error("autosave must leave the share UUID out of the upsert columns")
			}
			var row struct {
				BrowserID string          `json:"browser_id"`
				Save      json.RawMessage `json:"save"`
			}
			if err := json.NewDecoder(r.Body).Decode(&row); err != nil {
				t.Error(err)
			}
			if row.BrowserID == ownerID || !browserID.MatchString(row.BrowserID) {
				t.Error("database must receive the hashed browser credential")
			}
			snapshot = row.Save
			w.WriteHeader(http.StatusCreated)
		case "GET /rest/v1/" + saves:
			w.Write([]byte(`[{"uuid":"` + uuid + `"}]`))
		case "PATCH /rest/v1/" + saves:
			if r.URL.Query().Get("uuid") != "eq."+uuid || r.URL.Query().Get("select") != "save" || r.Header.Get("Prefer") != "return=representation" {
				t.Error("share visit must update and return just the requested save")
			}
			var visit map[string]time.Time
			if err := json.NewDecoder(r.Body).Decode(&visit); err != nil || len(visit) != 1 || visit["last_shared_at"].IsZero() {
				t.Errorf("expected a share visit timestamp: %v", err)
			}
			w.Write([]byte(`[{"save":` + string(snapshot) + `}]`))
		default:
			t.Errorf("unexpected Supabase request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	handler := newHandler(context.Background(), "https://supabase.test", "sb_secret_test", &http.Client{Transport: supabase})
	request := func(method, path, credential string, body io.Reader, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, body)
		if credential != "" {
			r.Header.Set("Authorization", "Bearer "+credential)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		return w
	}

	first := `{"version":2,"offers":[{"company":"first"}]}`
	latest := `{"version":2,"offers":[{"company":"latest"}]}`
	request("PUT", "/api/save", ownerID, strings.NewReader(first), http.StatusNoContent)
	share := request("POST", "/api/share", ownerID, nil, http.StatusOK)
	if !strings.Contains(share.Body.String(), uuid) || strings.Contains(share.Body.String(), ownerID) {
		t.Fatalf("unexpected share response: %s", share.Body)
	}
	request("PUT", "/api/save", uuid, strings.NewReader(latest), http.StatusUnauthorized)
	request("PUT", "/api/save", ownerID, strings.NewReader(latest), http.StatusNoContent)
	again := request("POST", "/api/share", ownerID, nil, http.StatusOK)
	if again.Body.String() != share.Body.String() {
		t.Fatalf("share UUID changed: %s", again.Body)
	}
	read := request("GET", "/api/share/"+uuid, "", nil, http.StatusOK)
	if !bytes.Equal(bytes.TrimSpace(read.Body.Bytes()), []byte(latest)) || read.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected share data or caching headers: %s %v", read.Body, read.Header())
	}
}

func TestDeleteExpiredSavesRequiresStaleUpdateAndShareVisit(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	client := &http.Client{Transport: testTransport(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.Method != http.MethodDelete || r.URL.Path != "/rest/v1/"+saves ||
			query.Get("updated_at") != "lt.2026-11-16T12:00:00Z" ||
			query.Get("or") != "(last_shared_at.is.null,last_shared_at.lt.2026-11-16T12:00:00Z)" ||
			r.Header.Get("Prefer") != "return=minimal" {
			t.Errorf("unexpected cleanup request: %s %s", r.Method, r.URL)
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	db := store{base: "https://supabase.test/rest/v1/", key: "test", client: client}
	if err := db.deleteExpiredSaves(context.Background(), now); err != nil {
		t.Fatal(err)
	}
}

type failingTransport struct{ err error }

func (f failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, f.err
}

func TestStorageErrorsExcludePrivateData(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{context.DeadlineExceeded, "timeout"},
		{context.Canceled, "canceled"},
		{errors.New("private transport details"), "transport_error"},
	} {
		db := store{base: "https://private.test/", key: "private-key", client: &http.Client{Transport: failingTransport{tc.err}}}
		for _, method := range []string{"POST", "GET", "PATCH", "DELETE"} {
			err := db.request(context.Background(), method, saves, url.Values{"uuid": {"eq.private-share"}}, "private-body", "", nil)
			if err == nil || !strings.HasPrefix(err.Error(), method+" "+tc.want+" stage=connect elapsed=") || strings.Contains(err.Error(), "private") {
				t.Errorf("unexpected diagnostic for %s: %v", method, err)
			}
		}
	}
}
