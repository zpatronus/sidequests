package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestVueGameRoutes(t *testing.T) {
	app := handler()
	for _, appPath := range []string{"/god-of-avalon/", "/one-night-werewolf/"} {
		t.Run(strings.Trim(appPath, "/"), func(t *testing.T) {
			get := func(url string) *httptest.ResponseRecorder {
				t.Helper()
				w := httptest.NewRecorder()
				app.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
				if w.Code != 200 {
					t.Fatalf("%s: %d", url, w.Code)
				}
				return w
			}
			page := get(appPath + "room?room=aA")
			if get(appPath+"favicon.ico").Header().Get("Cache-Control") != "public, max-age=86400" {
				t.Fatal("favicon TTL")
			}
			urls := regexp.MustCompile(`(?:href|src)="([^"]+\.(?:css|js))"`).FindAllStringSubmatch(page.Body.String(), -1)
			if len(urls) == 0 {
				t.Fatal("missing frontend bundle")
			}
			for _, match := range urls {
				if !strings.HasPrefix(match[1], appPath) || get(match[1]).Header().Get("Cache-Control") != "no-store" {
					t.Fatal(match[1])
				}
			}
			if page.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("entry cache")
			}
			csrf := get(appPath + "api/csrf/")
			var body map[string]any
			json.Unmarshal(csrf.Body.Bytes(), &body)
			token := body["token"]
			if token == nil {
				token = body["csrf_token"]
			}
			req := httptest.NewRequest("POST", appPath+"api/create_or_join_room/", strings.NewReader(`{"roomid":"abc","userid":"Player","userpsw":"0012"}`))
			req.AddCookie(csrf.Result().Cookies()[0])
			req.Header.Set("X-CSRFToken", token.(string))
			w := httptest.NewRecorder()
			app.ServeHTTP(w, req)
			body = nil
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["ok"] != true {
				t.Fatal(w.Body.String())
			}
		})
	}
}
