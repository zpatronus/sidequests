package blindbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zpatronus/sidequests/internal/roomdb"
)

func call(t *testing.T, next http.HandlerFunc, addr string, cookie *http.Cookie, c command) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	query := httptest.NewRequest("POST", "https://test.example/", bytes.NewReader(data))
	query.RemoteAddr = addr + ":1234"
	query.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		query.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	next(response, query)
	return response
}

func unpack[T any](t *testing.T, response *httptest.ResponseRecorder, status int) T {
	t.Helper()
	if response.Code != status {
		t.Fatalf("got HTTP %d, want %d: %s", response.Code, status, response.Body)
	}
	var value T
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestBlindBoxLifecycle(t *testing.T) {
	var now = time.Now()
	path := filepath.Join(t.TempDir(), "rooms.sqlite")
	start := func() *server {
		db, err := roomdb.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return &server{db: db, now: func() time.Time { return now }, listeners: map[string]map[chan event]viewer{}}
	}
	s := start()
	defer func() { s.db.Close() }()
	create := call(t, s.entry(true), "192.0.2.1", nil, command{Title: "校园礼物", Name: "Alex小林12", Total: 4, Prizes: []prize{{"校庆明信片", 4}}, Rule: rule{Unit: "hour", Count: 2, Capacity: 2}})
	host := create.Result().Cookies()[0]
	lobby := unpack[board](t, create, 200)
	if lobby.Total != 4 || len(lobby.Boxes) != 0 || len(lobby.Prizes) != 1 || lobby.Prizes[0] != (prize{Text: "校庆明信片", Count: 4}) {
		t.Fatal(create.Body)
	}
	joined := call(t, s.entry(false), "192.0.2.1", nil, command{Code: lobby.Code, Name: "同学"})
	guest := joined.Result().Cookies()[0]
	unpack[board](t, joined, 200)
	open := func(addr string, cookie *http.Cookie, number int, request int) *httptest.ResponseRecorder {
		return call(t, s.open, addr, cookie, command{Code: lobby.Code, Number: number, Request: fmt.Sprintf("%064x", request)})
	}
	updates := make(chan event, 4)
	s.listeners[lobby.Code] = map[chan event]viewer{updates: {}}
	first := unpack[claimResult](t, open("192.0.2.1", host, 1, 1), 200)
	select {
	case e := <-updates:
		if e != first.event {
			t.Fatal(e)
		}
	default:
		t.Fatal("opening was not broadcast")
	}
	if retry := unpack[claimResult](t, open("192.0.2.1", host, 1, 1), 200); retry != first {
		t.Fatal(retry)
	}
	unpack[apiError](t, open("192.0.2.1", guest, 1, 2), 409)
	second := unpack[claimResult](t, open("192.0.2.1", guest, 2, 5), 200)
	if first.Balance.Remaining != 1 || second.Balance.Remaining != 0 {
		t.Fatal(first.Balance, second.Balance)
	}
	unpack[apiError](t, open("192.0.2.1", guest, 3, 4), 429)
	now = now.Add(time.Second)
	s.db.Close()
	s = start()
	unpack[apiError](t, open("192.0.2.1", host, 3, 6), 429)
	resumed := unpack[board](t, call(t, s.entry(false), "192.0.2.3", host, command{Code: lobby.Code}), 200)
	if resumed.Opened != 2 || resumed.Boxes[0].By != "Alex小林12" || resumed.Boxes[1].By != "同学" {
		t.Fatal(resumed)
	}
	now = now.Add(time.Hour)
	unpack[event](t, open("192.0.2.1", host, 3, 7), 200)
	now = now.Add(time.Second)
	unpack[event](t, open("192.0.2.1", host, 4, 8), 200)
	finished := unpack[board](t, call(t, s.entry(false), "192.0.2.3", host, command{Code: lobby.Code}), 200)
	prizes := 0
	for _, box := range finished.Boxes {
		if box.Prize != "" {
			prizes++
		}
	}
	if finished.Opened != 4 || prizes != 4 || !finished.Ends.Equal(lobby.Ends) {
		t.Fatal(finished)
	}
	now = lobby.Ends
	unpack[apiError](t, call(t, s.entry(false), "192.0.2.3", host, command{Code: lobby.Code}), 404)
	if err := s.db.Sweep(gameKey, now); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentClaimsAndLiveSnapshot(t *testing.T) {
	now := time.Now()
	s := &server{rooms: map[string]*draw{}, listeners: map[string]map[chan event]viewer{}, now: func() time.Time { return now }}
	created := call(t, s.entry(true), "192.0.2.1", nil, command{Title: "礼物", Name: "Alpha", Total: 2, Prizes: []prize{{"卡片", 2}}, Rule: rule{Unit: "day", Count: 1}})
	lobby := unpack[board](t, created, 200)
	guest := call(t, s.entry(false), "192.0.2.2", nil, command{Code: lobby.Code, Name: "Beta"})
	cookies := []*http.Cookie{created.Result().Cookies()[0], guest.Result().Cookies()[0]}
	responses := make(chan int, 2)
	var waiting sync.WaitGroup
	for index, cookie := range cookies {
		waiting.Add(1)
		go func() {
			defer waiting.Done()
			response := call(t, s.open, fmt.Sprintf("192.0.2.%d", index+1), cookie, command{Code: lobby.Code, Number: 1, Request: fmt.Sprintf("%064x", index+1)})
			responses <- response.Code
		}()
	}
	waiting.Wait()
	a, b := <-responses, <-responses
	if (a != 200 || b != 409) && (a != 409 || b != 200) {
		t.Fatalf("claim results: %d, %d", a, b)
	}

	response := httptest.NewRecorder()
	// A canceled request still sends its initial snapshot before exiting.
	request := httptest.NewRequest("GET", "/api/events/"+lobby.Code, nil)
	request.SetPathValue("code", lobby.Code)
	request.AddCookie(cookies[0])
	ctx, cancel := context.WithCancel(request.Context())
	cancel()
	s.events(response, request.WithContext(ctx))
	reader := bufio.NewScanner(response.Body)
	if !reader.Scan() || reader.Text() != "event: board" || !reader.Scan() {
		t.Fatal(response.Body)
	}
	var snapshot board
	if err := json.Unmarshal([]byte(strings.TrimPrefix(reader.Text(), "data: ")), &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Opened != 1 || len(snapshot.Boxes) != 1 || snapshot.Boxes[0].By == "" {
		t.Fatal(snapshot)
	}
}

func TestNameAndTrustedIP(t *testing.T) {
	for name, expected := range map[string]bool{"Alex小林12": true, "Alex小林123": false, "甲乙丙丁戊": true, "甲乙丙丁戊己": false, "Alex🙂": false} {
		if nameOK(name) != expected {
			t.Fatal(name)
		}
	}
	request := httptest.NewRequest("GET", "/", nil)
	request.RemoteAddr = "10.0.0.3:1234"
	request.Header.Set("CF-Connecting-IP", "2001:db8::42")
	local := &server{}
	proxy := &server{trustCloudflare: true}
	if local.clientIP(request) != "10.0.0.3" || proxy.clientIP(request) != "2001:db8::42" {
		t.Fatal("unexpected client IP")
	}
	request.Header.Add("CF-Connecting-IP", "192.0.2.2")
	if proxy.clientIP(request) != "" {
		t.Fatal("accepted ambiguous client IP")
	}
}

func TestFreshCookiesShareCloudflareIPLimit(t *testing.T) {
	now := time.Now()
	s := &server{rooms: map[string]*draw{}, listeners: map[string]map[chan event]viewer{}, trustCloudflare: true, now: func() time.Time { return now }}
	setup := command{Title: "Test", Name: "Host", Total: 3, Prizes: []prize{{"卡片", 3}}, Rule: rule{Unit: "minute", Every: 10, Capacity: 1}}
	created := call(t, s.entry(true), "10.50.0.3", nil, setup)
	lobby := unpack[board](t, created, 200)
	open := func(code string, cookie *http.Cookie, ip string, box int) *httptest.ResponseRecorder {
		return call(t, func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("CF-Connecting-IP", ip)
			s.open(w, r)
		}, "10.50.0.3", cookie, command{Code: code, Number: box, Request: fmt.Sprintf("%064x", box)})
	}
	unpack[event](t, open(lobby.Code, created.Result().Cookies()[0], "2001:db8::1", 1), 200)
	for i := range 12 {
		joined := call(t, s.entry(false), "10.50.0.3", nil, command{Code: lobby.Code, Name: fmt.Sprintf("Guest%d", i)})
		unpack[board](t, joined, 200)
		cookie := joined.Result().Cookies()[0]
		now = now.Add(time.Second)
		rejected := unpack[apiError](t, open(lobby.Code, cookie, "2001:db8::1", 2), 429)
		if rejected.Code != "cooldown_ip" || rejected.RetryMS != int64(599-i)*1000 {
			t.Fatal(rejected)
		}
	}
	other := call(t, s.entry(false), "10.50.0.3", nil, command{Code: lobby.Code, Name: "Other"})
	unpack[event](t, open(lobby.Code, other.Result().Cookies()[0], "2001:db8::2", 2), 200)
	host := created.Result().Cookies()[0]
	secondDraw := unpack[board](t, call(t, s.entry(true), "10.50.0.3", host, setup), 200)
	unpack[event](t, open(secondDraw.Code, host, "2001:db8::1", 1), 200)

}

func TestOneOpeningPerConfiguredInterval(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		rule     rule
		interval time.Duration
	}{
		{rule{Unit: "second", Every: 5}, 5 * time.Second},
		{rule{Unit: "minute", Every: 10}, 10 * time.Minute},
		{rule{Unit: "hour", Every: 2}, 2 * time.Hour},
	} {
		t.Run(tc.rule.Unit, func(t *testing.T) {
			if !tc.rule.valid() {
				t.Fatal(tc.rule)
			}
			d := draw{Rule: tc.rule}
			for range defaultCapacity {
				d.Boxes = append(d.Boxes, box{Open: &opening{By: "A", IP: "ip", At: now}})
			}
			if balance, wait := d.tokens("B", "ip", now.Add(tc.interval-time.Second)); balance.Remaining != 0 || wait != time.Second {
				t.Fatal(balance, wait)
			}
			if balance, wait := d.tokens("A", "another-ip", now.Add(2*tc.interval)); balance.Remaining != 2 || wait != 0 {
				t.Fatal(balance, wait)
			}
			if balance, _ := d.tokens("A", "ip", now.Add(20*tc.interval)); balance.Remaining != defaultCapacity || balance.Capacity != defaultCapacity {
				t.Fatal(balance)
			}
		})
	}
	for _, invalid := range []rule{{Unit: "second", Every: 1, Capacity: 11}, {Unit: "second", Every: 1, Capacity: -1}, {Unit: "hour", Every: 169}, {Unit: "second", Every: 2, Count: 2}, {Unit: "day", Every: 2}} {
		if invalid.valid() {
			t.Fatal(invalid)
		}
	}
}

func TestPageReferencesVersionedAssets(t *testing.T) {
	h := Handler(context.Background(), nil, false)
	page := httptest.NewRecorder()
	h.ServeHTTP(page, httptest.NewRequest("GET", "/", nil))
	for _, pattern := range []string{`app-[0-9a-f]{16}\.js`, `style-[0-9a-f]{16}\.css`} {
		file := regexp.MustCompile(pattern).FindString(page.Body.String())
		if file == "" {
			t.Fatal("missing versioned asset", pattern)
		}
		response := httptest.NewRecorder()
		h.ServeHTTP(response, httptest.NewRequest("GET", "/"+file, nil))
		if response.Code != 200 || response.Body.Len() == 0 {
			t.Fatalf("%s: %d", file, response.Code)
		}
	}
}

func TestDrawBoxCountLimit(t *testing.T) {
	s := &server{rooms: map[string]*draw{}, now: time.Now}
	c := command{Title: "Box limit", Name: "Host", Total: 1001, Rule: rule{Unit: "once", Count: 1}}
	rejected := unpack[apiError](t, call(t, s.entry(true), "192.0.2.1", nil, c), 400)
	if rejected.Code != "total" {
		t.Fatal(rejected)
	}
	c.Total = 1000
	if rejected := unpack[apiError](t, call(t, s.entry(true), "192.0.2.1", nil, c), 400); rejected.Code != "prizes" {
		t.Fatal(rejected)
	}
	c.Prizes = []prize{{Text: "Gift", Count: 1}}
	created := unpack[board](t, call(t, s.entry(true), "192.0.2.1", nil, c), 200)
	if created.Total != 1000 {
		t.Fatal(created.Total)
	}
}

func TestDrawClosesWhenLastPrizeIsClaimed(t *testing.T) {
	now := time.Now()
	s := &server{rooms: map[string]*draw{}, listeners: map[string]map[chan event]viewer{}, now: func() time.Time { return now }}
	created := call(t, s.entry(true), "192.0.2.1", nil, command{Title: "Test", Name: "Host", Total: 3, Prizes: []prize{{"Card", 1}}, Rule: rule{Unit: "second", Every: 1}})
	lobby := unpack[board](t, created, 200)
	if lobby.Closed {
		t.Fatal(lobby)
	}
	cookie := created.Result().Cookies()[0]
	var gift, blank int
	for i, b := range s.rooms[lobby.Code].Boxes {
		if b.Prize != "" {
			gift = i + 1
		} else {
			blank = i + 1
		}
	}
	claim := command{Code: lobby.Code, Number: gift, Request: fmt.Sprintf("%064x", 1)}
	result := unpack[claimResult](t, call(t, s.open, "192.0.2.1", cookie, claim), 200)
	if !result.Closed || result.Box.Prize != "Card" {
		t.Fatal(result)
	}
	if replay := unpack[claimResult](t, call(t, s.open, "192.0.2.1", cookie, claim), 200); replay != result {
		t.Fatal(replay)
	}
	now = now.Add(time.Second)
	claim.Number = blank
	claim.Request = fmt.Sprintf("%064x", 2)
	if err := unpack[apiError](t, call(t, s.open, "192.0.2.1", cookie, claim), 409); err.Code != "closed" {
		t.Fatal(err)
	}
	board := unpack[board](t, call(t, s.entry(false), "192.0.2.1", cookie, command{Code: lobby.Code}), 200)
	if !board.Closed || board.Opened != 1 || !board.Ends.Equal(lobby.Ends) {
		t.Fatal(board)
	}
}

func TestLegacyDrawUsesFiveTokensAfterRestart(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	db, err := roomdb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: browserCookie, Value: strings.Repeat("a", 64)}
	code := "ABCDEF012345"
	old := draw{Title: "Existing", Owner: "Host", Secret: "existing", Ends: now.Add(lifetime),
		Rule:    rule{Unit: "minute", Every: 10},
		Players: map[string]string{digest("existing", "browser:"+cookie.Value): "Host"},
		Boxes:   make([]box, 7), Opened: 1}
	for i := range old.Boxes {
		old.Boxes[i].Prize = "Gift"
	}
	old.Boxes[0].Open = &opening{By: "Host", IP: digest("existing", "ip:192.0.2.1"), At: now, Request: fmt.Sprintf("%064x", 1)}
	if err = db.Save(gameKey, code, old.Ends, &old); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = roomdb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &server{db: db, now: func() time.Time { return now }}
	view := unpack[board](t, call(t, s.entry(false), "192.0.2.1", cookie, command{Code: code}), 200)
	if view.Rule.Capacity != 5 || view.Opened != 1 {
		t.Fatal(view)
	}
	open := func(n int) *httptest.ResponseRecorder {
		return call(t, s.open, "192.0.2.1", cookie, command{Code: code, Number: n, Request: fmt.Sprintf("%064x", n)})
	}
	for i := 2; i <= 5; i++ {
		result := unpack[claimResult](t, open(i), 200)
		if result.Balance.Remaining != 5-i || result.Balance.Capacity != 5 {
			t.Fatal(result)
		}
	}
	blocked := unpack[apiError](t, open(6), 429)
	if blocked.RetryMS != 600000 || blocked.Balance == nil || blocked.Balance.Remaining != 0 {
		t.Fatal(blocked)
	}
	now = now.Add(10 * time.Minute)
	if result := unpack[claimResult](t, open(6), 200); result.Balance.Remaining != 0 {
		t.Fatal(result)
	}
}

func TestGiftLimitAndLiveBalance(t *testing.T) {
	now := time.Now()
	s := &server{rooms: map[string]*draw{}, listeners: map[string]map[chan event]viewer{}, now: func() time.Time { return now }}
	setup := command{Title: "Gifts", Name: "Host", Total: 3, Prizes: []prize{{"Card", 3}}, Rule: rule{Unit: "minute", Every: 10, GiftLimit: 1}}
	created := call(t, s.entry(true), "192.0.2.1", nil, setup)
	lobby := unpack[board](t, created, 200)
	if lobby.Balance.Remaining != 5 || lobby.Balance.RefillEveryMS != 600000 {
		t.Fatal(lobby.Balance)
	}
	s.rooms[lobby.Code].Boxes[1].Prize = ""
	host := created.Result().Cookies()[0]
	guest := call(t, s.entry(false), "192.0.2.1", nil, command{Code: lobby.Code, Name: "Guest"}).Result().Cookies()[0]
	other := call(t, s.entry(false), "192.0.2.2", nil, command{Code: lobby.Code, Name: "Other"}).Result().Cookies()[0]
	shared, unrelated := make(chan event, 2), make(chan event, 2)
	s.listeners[lobby.Code] = map[chan event]viewer{
		shared:    {name: "Guest", ip: digest(s.rooms[lobby.Code].Secret, "ip:192.0.2.1")},
		unrelated: {name: "Other", ip: digest(s.rooms[lobby.Code].Secret, "ip:192.0.2.2")},
	}
	open := func(cookie *http.Cookie, ip string, n int) *httptest.ResponseRecorder {
		return call(t, s.open, ip, cookie, command{Code: lobby.Code, Number: n, Request: fmt.Sprintf("%064x", n)})
	}
	first := unpack[claimResult](t, open(host, "192.0.2.1", 1), 200)
	if first.Balance.Remaining != 4 || first.Balance.GiftsWon != 1 || first.Balance.NextRefillMS-now.UnixMilli() != 600000 {
		t.Fatal(first)
	}
	if update := <-shared; update.BalanceUpdate == nil || *update.BalanceUpdate != first.Balance {
		t.Fatal(update)
	}
	if update := <-unrelated; update.BalanceUpdate != nil {
		t.Fatal(update)
	}
	for _, attempt := range []struct {
		cookie *http.Cookie
		ip     string
	}{{host, "192.0.2.2"}, {guest, "192.0.2.1"}} {
		problem := unpack[apiError](t, open(attempt.cookie, attempt.ip, 2), 409)
		if problem.Code != "gift_limit" || problem.Balance.Remaining != 4 {
			t.Fatal(problem)
		}
	}
	unpack[claimResult](t, open(other, "192.0.2.2", 2), 200)
}
