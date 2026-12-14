package blindbox

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zpatronus/sidequests/internal/roomdb"
)

//go:embed index.html app.js style.css illustration.svg
var assets embed.FS

const (
	gameKey         = "blindbox"
	browserCookie   = "blindbox_browser"
	lifetime        = 7 * 24 * time.Hour
	maxBoxes        = 1000
	maxPlayers      = 10000
	defaultCapacity = 5
	maxCapacity     = 10
)

var codePattern = regexp.MustCompile("^[A-F0-9]{12}$")
var tokenPattern = regexp.MustCompile("^[a-f0-9]{64}$")

type prize struct {
	Text  string
	Count int
}

type rule struct {
	Unit      string
	Count     int `json:",omitempty"` // successful openings per unit on older draws
	Every     int `json:",omitempty"` // one refill per this many units
	Capacity  int `json:",omitempty"`
	GiftLimit int `json:",omitempty"`
}

func (r rule) interval() time.Duration {
	var unit time.Duration
	switch r.Unit {
	case "day":
		unit = 24 * time.Hour
	case "hour":
		unit = time.Hour
	case "minute":
		unit = time.Minute
	case "second":
		unit = time.Second
	default:
		return 0
	}
	return unit * time.Duration(max(1, r.Every))
}

func (r rule) capacity() int {
	if r.Capacity == 0 {
		return defaultCapacity
	}
	return r.Capacity
}

func (r rule) refillInterval() time.Duration {
	return r.interval() / time.Duration(max(1, r.Count))
}

func (r rule) valid() bool {
	if r.Capacity < 0 || r.Capacity > maxCapacity || r.GiftLimit < 0 || r.GiftLimit > maxBoxes {
		return false
	}
	switch r.Unit {
	case "once", "day":
		return r.Count == 1 && r.Every == 0
	case "hour", "minute", "second":
		unit := rule{Unit: r.Unit}.interval()
		if r.Every != 0 {
			return r.Count == 0 && r.Every >= 1 && r.Every <= int(lifetime/unit)
		}
		return r.Count >= 1 && r.Count <= int(unit/time.Second)
	}
	return false
}

type opening struct {
	By      string
	At      time.Time
	IP      string
	Request string
}

type box struct {
	Prize string
	Open  *opening
}

type draw struct {
	Title   string
	Owner   string
	Secret  string
	Ends    time.Time
	Rule    rule
	Boxes   []box
	Opened  int
	Players map[string]string // browser-cookie digest -> display ID
}

type publicBox struct {
	Number int
	By     string
	Prize  string
}

type board struct {
	Code, Title, Owner, You string
	Ends                    time.Time
	Rule                    rule
	Total, Opened           int
	Closed                  bool
	Boxes                   []publicBox
	Prizes                  []prize
	Balance                 tokenBalance
}

type event struct {
	Box           publicBox
	Opened        int
	Closed        bool
	Expired       bool
	BalanceUpdate *tokenBalance `json:"Balance,omitempty"`
}

type tokenBalance struct {
	Remaining     int
	Capacity      int
	GiftsWon      int
	Opened        int
	AsOfMS        int64
	NextRefillMS  int64
	RefillEveryMS int64
}

type claimResult struct {
	event
	Balance tokenBalance
}

type command struct {
	Code, Name, Title, Request string
	Total, Number              int
	Prizes                     []prize
	Rule                       rule
}

type apiError struct {
	Code, Message string
	RetryMS       int64
	Balance       *tokenBalance `json:",omitempty"`
}

type viewer struct{ name, ip string }

type server struct {
	mu              sync.Mutex
	db              *roomdb.Store
	rooms           map[string]*draw
	listeners       map[string]map[chan event]viewer
	trustCloudflare bool
	now             func() time.Time
}

func Handler(ctx context.Context, db *roomdb.Store, trustCloudflare bool) http.Handler {
	s := &server{db: db, rooms: make(map[string]*draw), listeners: make(map[string]map[chan event]viewer), trustCloudflare: trustCloudflare, now: time.Now}
	if ctx.Done() != nil {
		go s.maintain(ctx)
	}
	mux := http.NewServeMux()
	page, _ := assets.ReadFile("index.html")
	script, _ := assets.ReadFile("app.js")
	style, _ := assets.ReadFile("style.css")
	versionedName := func(name, ext string, data []byte) string {
		sum := sha256.Sum256(data)
		return fmt.Sprintf("%s-%x.%s", name, sum[:8], ext)
	}
	scriptName := versionedName("app", "js", script)
	styleName := versionedName("style", "css", style)
	html := strings.NewReplacer(`src="app.js"`, `src="`+scriptName+`"`, `href="style.css"`, `href="`+styleName+`"`).Replace(string(page))
	for _, asset := range []struct {
		route, mime string
		data        []byte
	}{
		{"/{$}", "text/html; charset=utf-8", []byte(html)},
		{"/app.js", "text/javascript; charset=utf-8", script},
		{"/" + scriptName, "text/javascript; charset=utf-8", script},
		{"/style.css", "text/css; charset=utf-8", style},
		{"/" + styleName, "text/css; charset=utf-8", style},
	} {
		mux.HandleFunc("GET "+asset.route, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", asset.mime)
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; object-src 'none'")
			w.Write(asset.data)
		})
	}
	mux.HandleFunc("GET /illustration.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		http.ServeFileFS(w, r, assets, "illustration.svg")
	})
	mux.HandleFunc("POST /api/create", s.entry(true))
	mux.HandleFunc("POST /api/join", s.entry(false))
	mux.HandleFunc("POST /api/open", s.open)
	mux.HandleFunc("GET /api/events/{code}", s.events)
	return mux
}

func (s *server) maintain(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.mu.Lock()
			now := s.now()
			if s.db != nil {
				if err := s.db.Sweep(gameKey, now); err != nil {
					log.Printf("expire blind boxes: %v", err)
				}
			} else {
				for code, d := range s.rooms {
					if !d.Ends.After(now) {
						delete(s.rooms, code)
					}
				}
			}
			s.mu.Unlock()
		}
	}
}

func (s *server) read(code string, now time.Time) (*draw, error) {
	if s.db == nil {
		d := s.rooms[code]
		if d != nil && !d.Ends.After(now) {
			delete(s.rooms, code)
			return nil, nil
		}
		return d, nil
	}
	raw, err := s.db.ReadActive(gameKey, code, now)
	if err != nil || raw == nil {
		return nil, err
	}
	var d draw
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func (s *server) save(code string, d *draw) error {
	if s.db == nil {
		s.rooms[code] = d
		return nil
	}
	return s.db.Save(gameKey, code, d.Ends, d)
}

func randomHex(size int) (string, error) {
	raw := make([]byte, size)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func digest(secret, value string) string {
	hash := hmac.New(sha256.New, []byte(secret))
	hash.Write([]byte(value))
	return hex.EncodeToString(hash.Sum(nil))
}

func nameOK(name string) bool {
	width := 0
	for _, r := range name {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			width++
		case unicode.Is(unicode.Han, r):
			width += 2
		default:
			return false
		}
	}
	return width > 0 && width <= 10
}

func prepare(c command) ([]box, bool, error) {
	if !c.Rule.valid() || len(c.Prizes) > 100 || c.Title == "" || utf8.RuneCountInString(c.Title) > 60 {
		return nil, false, nil
	}
	out := make([]box, c.Total)
	used := 0
	for _, p := range c.Prizes {
		p.Text = strings.TrimSpace(p.Text)
		if p.Text == "" || utf8.RuneCountInString(p.Text) > 120 || p.Count < 1 || p.Count > len(out)-used {
			return nil, false, nil
		}
		for range p.Count {
			out[used].Prize = p.Text
			used++
		}
	}
	for i := len(out) - 1; i > 0; i-- {
		j, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return nil, false, err
		}
		out[i], out[j.Int64()] = out[j.Int64()], out[i]
	}
	return out, true, nil
}

func request(w http.ResponseWriter, r *http.Request) (command, bool) {
	var c command
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		fail(w, 415, "invalid", "需要 JSON 请求", 0)
		return c, false
	}
	reader := json.NewDecoder(http.MaxBytesReader(w, r.Body, 96<<10))
	if reader.Decode(&c) != nil || reader.Decode(new(any)) != io.EOF {
		fail(w, 400, "invalid", "请求格式不正确", 0)
		return c, false
	}
	c.Code = strings.ToUpper(strings.TrimSpace(c.Code))
	c.Name = strings.TrimSpace(c.Name)
	c.Title = strings.TrimSpace(c.Title)
	return c, true
}

func jsonResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, status int, code, message string, wait time.Duration) {
	writeAPIError(w, status, apiError{Code: code, Message: message}, wait)
}

func writeAPIError(w http.ResponseWriter, status int, problem apiError, wait time.Duration) {
	if wait > 0 {
		w.Header().Set("Retry-After", fmt.Sprint((wait+time.Second-1)/time.Second))
	}
	problem.RetryMS = wait.Milliseconds()
	jsonResponse(w, status, problem)
}

func storageError(w http.ResponseWriter, err error) {
	log.Printf("blind box storage: %v", err)
	fail(w, 503, "storage", "暂时无法保存，请重试", 0)
}

func (s *server) clientIP(r *http.Request) string {
	if s.trustCloudflare {
		// Only enable this when Deplexo accepts traffic through the trusted Cloudflare path.
		if values := r.Header.Values("CF-Connecting-IP"); len(values) == 1 {
			if ip, err := netip.ParseAddr(strings.TrimSpace(values[0])); err == nil && ip.Zone() == "" {
				return ip.Unmap().String()
			}
		}
		return ""
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().String()
	}
	return ""
}

func browserToken(r *http.Request) string {
	c, err := r.Cookie(browserCookie)
	if err == nil && tokenPattern.MatchString(c.Value) {
		return c.Value
	}
	return ""
}

func setBrowserCookie(w http.ResponseWriter, r *http.Request, token string) {
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	local := host == "localhost" || ip != nil && ip.IsLoopback()
	http.SetCookie(w, &http.Cookie{Name: browserCookie, Value: token, Path: "/blind-box/", HttpOnly: true, Secure: r.TLS != nil || !local, SameSite: http.SameSiteLaxMode, MaxAge: int(lifetime / time.Second)})
}

func (s *server) entry(create bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := request(w, r)
		if !ok {
			return
		}
		if !create && !codePattern.MatchString(c.Code) {
			fail(w, 400, "code", "请输入有效的盲盒邀请码", 0)
			return
		}
		token := browserToken(r)
		if token == "" {
			var err error
			token, err = randomHex(32)
			if err != nil {
				storageError(w, err)
				return
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		now := s.now()
		var d *draw
		if create {
			if !nameOK(c.Name) {
				fail(w, 400, "name", "ID 最多 10 格，汉字占 2 格", 0)
				return
			}
			count, err := s.count(now)
			if err != nil {
				storageError(w, err)
				return
			}
			if count >= roomdb.MaxActiveRooms {
				fail(w, 409, "capacity", "盲盒房间已达上限，请稍后再试", 0)
				return
			}
			if c.Total < 1 || c.Total > maxBoxes {
				fail(w, 400, "total", "盒子数量必须在 1 至 1000 之间", 0)
				return
			}
			if len(c.Prizes) == 0 {
				fail(w, 400, "prizes", "请至少添加一项奖品", 0)
				return
			}
			boxes, ok, err := prepare(c)
			if err != nil {
				storageError(w, err)
				return
			}
			if !ok {
				fail(w, 400, "setup", "请检查标题、盒子数量、奖品及开启频率", 0)
				return
			}
			secret, err := randomHex(32)
			if err != nil {
				storageError(w, err)
				return
			}
			for {
				code, err := randomHex(6)
				if err != nil {
					storageError(w, err)
					return
				}
				c.Code = strings.ToUpper(code)
				existing, err := s.read(c.Code, now)
				if err != nil {
					storageError(w, err)
					return
				}
				if existing == nil {
					break
				}
			}
			c.Rule.Capacity = c.Rule.capacity()
			d = &draw{Title: c.Title, Owner: c.Name, Secret: secret, Ends: now.Add(lifetime), Rule: c.Rule, Boxes: boxes, Players: map[string]string{}}
		} else {
			var err error
			d, err = s.read(c.Code, now)
			if err != nil {
				storageError(w, err)
				return
			}
			if d == nil {
				fail(w, 404, "expired", "盲盒不存在或已过期", 0)
				return
			}
		}
		key := digest(d.Secret, "browser:"+token)
		name := d.Players[key]
		if name == "" {
			if !nameOK(c.Name) {
				fail(w, 400, "name", "ID 最多 10 格，汉字占 2 格", 0)
				return
			}
			if len(d.Players) >= maxPlayers {
				fail(w, 409, "capacity", "本场盲盒的参与人数已满", 0)
				return
			}
			for _, other := range d.Players {
				if strings.EqualFold(other, c.Name) {
					fail(w, 409, "name", "这个 ID 已被使用", 0)
					return
				}
			}
			d.Players[key] = c.Name
			if err := s.save(c.Code, d); err != nil {
				storageError(w, err)
				return
			}
			name = c.Name
		}
		setBrowserCookie(w, r, token)
		jsonResponse(w, 200, d.board(c.Code, name, s.openingIP(r, d), now))
	}
}

func (s *server) count(now time.Time) (int, error) {
	if s.db != nil {
		return s.db.CountActive(gameKey, now)
	}
	count := 0
	for code, d := range s.rooms {
		if d.Ends.After(now) {
			count++
		} else {
			delete(s.rooms, code)
		}
	}
	return count, nil
}

func (d *draw) prizesExhausted() bool {
	for _, box := range d.Boxes {
		if box.Prize != "" && box.Open == nil {
			return false
		}
	}
	return true
}

func (d *draw) board(code, name, ip string, now time.Time) board {
	items := make([]publicBox, 0, d.Opened)
	totals := make(map[string]int)
	for i, b := range d.Boxes {
		if b.Prize != "" {
			totals[b.Prize]++
		}
		if b.Open != nil {
			items = append(items, publicBox{Number: i + 1, By: b.Open.By, Prize: b.Prize})
		}
	}
	prizes := make([]prize, 0, len(totals))
	for name, total := range totals {
		prizes = append(prizes, prize{Text: name, Count: total})
	}
	slices.SortFunc(prizes, func(a, b prize) int { return strings.Compare(a.Text, b.Text) })
	rule := d.Rule
	rule.Capacity = rule.capacity()
	balance, _ := d.tokens(name, ip, now)
	return board{Code: code, Title: d.Title, Owner: d.Owner, You: name, Ends: d.Ends, Rule: rule, Total: len(d.Boxes), Opened: d.Opened, Closed: d.prizesExhausted(), Boxes: items, Prizes: prizes, Balance: balance}
}

// History is the durable record of token usage. Replay it for the same
// browser OR IP, counting an opening that matches both only once.
func (d *draw) tokens(name, ip string, now time.Time) (tokenBalance, time.Duration) {
	times := make([]time.Time, 0)
	gifts := 0
	for _, b := range d.Boxes {
		if b.Open != nil && (b.Open.By == name || ip != "" && b.Open.IP == ip) {
			times = append(times, b.Open.At)
			if b.Prize != "" {
				gifts++
			}
		}
	}
	slices.SortFunc(times, func(a, b time.Time) int { return a.Compare(b) })
	capacity := d.Rule.capacity()
	remaining := capacity
	interval := d.Rule.refillInterval()
	var next time.Time
	refill := func(at time.Time) {
		if next.IsZero() || at.Before(next) {
			return
		}
		restored := min(capacity-remaining, 1+int(at.Sub(next)/interval))
		remaining += restored
		next = next.Add(time.Duration(restored) * interval)
		if remaining == capacity {
			next = time.Time{}
		}
	}
	for _, at := range times {
		refill(at)
		if remaining == capacity && interval > 0 {
			next = at.Add(interval)
		}
		remaining = max(0, remaining-1)
	}
	refill(now)
	wait := time.Duration(0)
	if remaining == 0 && !next.IsZero() {
		wait = max(0, next.Sub(now))
	}
	balance := tokenBalance{Remaining: remaining, Capacity: capacity, GiftsWon: gifts, Opened: d.Opened, AsOfMS: now.UnixMilli(), RefillEveryMS: interval.Milliseconds()}
	if !next.IsZero() {
		balance.NextRefillMS = next.UnixMilli()
	}
	return balance, wait
}

func (s *server) openingIP(r *http.Request, d *draw) string {
	ip := s.clientIP(r)
	if ip == "" {
		return ""
	}
	return digest(d.Secret, "ip:"+ip)
}

func (s *server) open(w http.ResponseWriter, r *http.Request) {
	c, ok := request(w, r)
	if !ok {
		return
	}
	if !codePattern.MatchString(c.Code) || !tokenPattern.MatchString(c.Request) {
		fail(w, 400, "invalid", "无效的开盒请求", 0)
		return
	}
	token := browserToken(r)
	if token == "" {
		fail(w, 403, "join", "请先加入盲盒", 0)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	d, err := s.read(c.Code, now)
	if err != nil {
		storageError(w, err)
		return
	}
	if d == nil {
		fail(w, 404, "expired", "盲盒不存在或已过期", 0)
		return
	}
	browser := digest(d.Secret, "browser:"+token)
	name := d.Players[browser]
	if name == "" {
		fail(w, 403, "join", "请先加入盲盒", 0)
		return
	}
	if c.Number < 1 || c.Number > len(d.Boxes) {
		fail(w, 400, "invalid", "找不到这个盒子", 0)
		return
	}
	b := &d.Boxes[c.Number-1]
	replay := b.Open != nil && b.Open.By == name && b.Open.Request == c.Request
	if b.Open == nil && d.prizesExhausted() {
		fail(w, 409, "closed", "奖品已全部开出", 0)
		return
	}
	ip := s.openingIP(r, d)
	if ip == "" && b.Open == nil {
		fail(w, 503, "client_ip", "暂时无法验证连接，请重试", 0)
		return
	}
	balance, wait := d.tokens(name, ip, now)
	if replay {
		jsonResponse(w, 200, claimResult{event: event{Box: publicBox{Number: c.Number, By: name, Prize: b.Prize}, Opened: d.Opened, Closed: d.prizesExhausted()}, Balance: balance})
		return
	}
	if b.Open != nil {
		writeAPIError(w, 409, apiError{Code: "taken", Message: "这个盒子被抢先打开了", Balance: &balance}, 0)
		return
	}
	if d.Rule.GiftLimit > 0 && balance.GiftsWon >= d.Rule.GiftLimit {
		writeAPIError(w, 409, apiError{Code: "gift_limit", Message: "已达到本场获奖上限", Balance: &balance}, 0)
		return
	}
	if balance.Remaining == 0 {
		browser, browserWait := d.tokens(name, "", now)
		problem := apiError{Balance: &balance}
		switch {
		case wait == 0 && browser.Remaining > 0:
			problem.Code, problem.Message = "spent_ip", "同一 IP 的开盒次数已用完"
		case wait == 0:
			problem.Code, problem.Message = "spent", "本场开盒次数已用完"
		case browser.Remaining > 0 || wait > browserWait:
			problem.Code, problem.Message = "cooldown_ip", "同一 IP 的开盒次数正在补充"
		default:
			problem.Code, problem.Message = "cooldown", "开盒次数正在补充"
		}
		writeAPIError(w, 429, problem, wait)
		return
	}
	b.Open = &opening{By: name, IP: ip, At: now, Request: c.Request}
	d.Opened++
	if err := s.save(c.Code, d); err != nil {
		storageError(w, err)
		return
	}
	update := event{Box: publicBox{Number: c.Number, By: name, Prize: b.Prize}, Opened: d.Opened, Closed: d.prizesExhausted()}
	s.broadcast(c.Code, d, name, ip, now, update)
	balance, _ = d.tokens(name, ip, now)
	jsonResponse(w, 200, claimResult{event: update, Balance: balance})
}

func (s *server) broadcast(code string, d *draw, opener, ip string, now time.Time, update event) {
	for ch, visitor := range s.listeners[code] {
		message := update
		if visitor.name == opener || visitor.ip != "" && visitor.ip == ip {
			balance, _ := d.tokens(visitor.name, visitor.ip, now)
			message.BalanceUpdate = &balance
		}
		select {
		case ch <- message:
		default:
			// Force a slow client to reconnect for a fresh snapshot.
			close(ch)
			delete(s.listeners[code], ch)
		}
	}
}

func (s *server) events(w http.ResponseWriter, r *http.Request) {
	code := strings.ToUpper(r.PathValue("code"))
	if !codePattern.MatchString(code) {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	now := s.now()
	d, err := s.read(code, now)
	if err != nil {
		s.mu.Unlock()
		storageError(w, err)
		return
	}
	if d == nil {
		s.mu.Unlock()
		fail(w, 404, "expired", "盲盒不存在或已过期", 0)
		return
	}
	token := browserToken(r)
	name := d.Players[digest(d.Secret, "browser:"+token)]
	if token == "" || name == "" {
		s.mu.Unlock()
		fail(w, 403, "join", "请先加入盲盒", 0)
		return
	}
	ip := s.openingIP(r, d)
	snapshot := d.board(code, name, ip, now)
	ch := make(chan event, 32)
	if s.listeners[code] == nil {
		s.listeners[code] = make(map[chan event]viewer)
	}
	s.listeners[code][ch] = viewer{name: name, ip: ip}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.listeners[code], ch)
		if len(s.listeners[code]) == 0 {
			delete(s.listeners, code)
		}
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	send := func(name string, value any) bool {
		data, err := json.Marshal(value)
		if err != nil {
			return false
		}
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
		return err == nil && controller.Flush() == nil
	}
	if !send("board", snapshot) {
		return
	}
	expires := time.NewTimer(d.Ends.Sub(now))
	defer expires.Stop()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-expires.C:
			send("expired", event{Expired: true})
			return
		case <-keepalive.C:
			if !send("ping", struct{}{}) {
				return
			}
		case update, ok := <-ch:
			if !ok || !send("opened", update) {
				return
			}
		}
	}
}
