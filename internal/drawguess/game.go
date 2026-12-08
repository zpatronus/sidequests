package drawguess

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	randv2 "math/rand/v2"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zpatronus/sidequests/internal/roomdb"
)

//go:embed index.html words.txt illustration.webp
var files embed.FS
var bank = func() []string {
	data, err := files.ReadFile("words.txt")
	if err != nil {
		panic(err)
	}
	return strings.Fields(string(data))
}()
var roomCode = regexp.MustCompile("^[A-Z0-9]{4,8}$")
var chinese = regexp.MustCompile("^[一-龥]{1,16}$")

func pinDigest(token, pin string) [32]byte { return sha256.Sum256([]byte(token + ":" + pin)) }

const idleLimit = 15 * time.Minute
const roundLimit = 90 * time.Second

type player struct {
	Name    string
	Score   int
	Token   string
	PINHash []byte
}
type stroke struct {
	X, Y, U, V float64
	Color      string
	Tool       string
	Width      int
}
type game struct {
	Players       []*player
	Drawer, Round int
	Eligible      int
	Answer        string
	Choices       []string
	Used          map[string]bool
	End, Active   time.Time
	Phase         string
	Solved        map[string]bool
	Strokes       []stroke
}
type command struct {
	Action, Room, Name, Token, Guess string
	PIN, NewPIN                      string
	Pick                             int
	Round                            int
	Strokes                          []stroke
}
type publicPlayer struct {
	Name  string
	Score int
}
type state struct {
	TotalRounds                                 int
	Winners                                     []string
	Players                                     []publicPlayer
	Drawer, Round, Characters, Solved, Eligible int
	Word, Phase                                 string
	Choices                                     []string
	End                                         int64
	Strokes                                     []stroke
	You                                         int
	Correct                                     bool
}
type pinAttempts struct {
	count int
	until time.Time
}

type server struct {
	sync.Mutex
	rooms    map[string]*game
	db       *roomdb.Store
	attempts map[string]pinAttempts
}

func Handler(ctx context.Context, db *roomdb.Store) http.Handler {
	s := &server{rooms: map[string]*game{}, db: db, attempts: map[string]pinAttempts{}}
	if ctx.Done() != nil {
		go s.maintain(ctx)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		data, _ := files.ReadFile("index.html")
		w.Write(data)
	})
	mux.HandleFunc("GET /illustration.webp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		http.ServeFileFS(w, r, files, "illustration.webp")
	})
	mux.HandleFunc("POST /api", s.api)
	return mux
}

func (s *server) maintain(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			s.Lock()
			for key, attempt := range s.attempts {
				if !now.Before(attempt.until) {
					delete(s.attempts, key)
				}
			}
			if s.db != nil {
				_ = s.db.Sweep("drawguess", now)
			}
			for code, g := range s.rooms {
				if now.Sub(g.Active) >= idleLimit {
					delete(s.rooms, code)
				}
			}
			s.Unlock()
		}
	}
}

func (g *game) totalRounds() int {
	if len(g.Players) <= 3 {
		return 2 * len(g.Players)
	}
	return len(g.Players)
}
func (g *game) finish() {
	g.Phase = "result"
	if g.Round == g.totalRounds() {
		g.Phase = "finished"
	}
	if len(g.Solved) < g.Eligible {
		g.Players[g.Drawer].Score += len(g.Solved)
	}
}
func (g *game) start(now time.Time) {
	if g.Round > 0 {
		g.Drawer = (g.Drawer + 1) % len(g.Players)
	}
	if len(bank)-len(g.Used) < 4 {
		clear(g.Used)
	}
	g.Choices = nil
	for len(g.Choices) < 4 {
		word := bank[randv2.IntN(len(bank))]
		if !g.Used[word] {
			g.Choices = append(g.Choices, word)
			g.Used[word] = true
		}
	}
	g.Answer = ""
	g.Round++
	g.Phase = "picking"
	g.End = now.Add(15 * time.Second)
	g.Eligible = len(g.Players) - 1
	g.Solved = map[string]bool{}
	g.Strokes = nil
}
func (g *game) pick(index int, now time.Time) {
	g.Answer = g.Choices[index]
	g.Choices = nil
	g.Phase = "drawing"
	g.End = now.Add(roundLimit)
}
func (s *server) api(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	var c command
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&c) != nil {
		http.Error(w, "请求无效", 400)
		return
	}
	s.Lock()
	out, err := s.update(c, time.Now())
	s.Unlock()
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		out = map[string]string{"Error": "暂时无法保存房间，请重试"}
	}
	json.NewEncoder(w).Encode(out)
}

func (s *server) update(c command, now time.Time) (any, error) {
	if c.Action == "create" {
		count := 0
		if s.db != nil {
			active, err := s.db.CountActive("drawguess", now)
			if err != nil {
				return nil, err
			}
			count = active
		} else {
			for _, room := range s.rooms {
				if now.Sub(room.Active) < idleLimit {
					count++
				}
			}
		}
		if count >= roomdb.MaxActiveRooms {
			return map[string]string{"Error": "已达到 100 个活跃房间，请加入现有房间或稍后再试"}, nil
		}

		for {
			var code [3]byte
			if _, err := rand.Read(code[:]); err != nil {
				return nil, err
			}
			c.Room = strings.ToUpper(hex.EncodeToString(code[:]))
			if s.db == nil {
				if s.rooms[c.Room] == nil {
					break
				}
			} else {
				existing, err := s.db.ReadActive("drawguess", c.Room, now)
				if err != nil {
					return nil, err
				}
				if existing == nil {
					break
				}
			}
		}
	}
	if s.db == nil {
		return s.apply(c, now), nil
	}
	c.Room = strings.ToUpper(strings.TrimSpace(c.Room))
	if !roomCode.MatchString(c.Room) {
		return s.apply(c, now), nil
	}
	raw, err := s.db.ReadActive("drawguess", c.Room, now)
	if err != nil {
		return nil, err
	}
	defer delete(s.rooms, c.Room)
	var oldPhase string
	if raw != nil {
		var current game
		if err = json.Unmarshal(raw, &current); err != nil {
			return nil, err
		}
		if current.Used == nil {
			current.Used = map[string]bool{}
		}
		if current.Solved == nil {
			current.Solved = map[string]bool{}
		}
		oldPhase = current.Phase
		s.rooms[c.Room] = &current
	}
	result := s.apply(c, now)
	current := s.rooms[c.Room]
	if current == nil {
		return result, nil
	}
	if c.Action == "state" && oldPhase == current.Phase {
		if current.Active.Equal(now) {
			err = s.db.Touch("drawguess", c.Room, now.Add(idleLimit))
		}
	} else if current.Active.Equal(now) {
		err = s.db.Save("drawguess", c.Room, current.Active.Add(idleLimit), current)
	}
	return result, err
}

func (s *server) apply(c command, now time.Time) any {
	fail := func(msg string) any { return map[string]string{"Error": msg} }
	c.Room = strings.ToUpper(strings.TrimSpace(c.Room))
	if !roomCode.MatchString(c.Room) {
		return fail("房间号须为 4 至 8 位字母或数字")
	}
	g := s.rooms[c.Room]
	if s.db == nil && g != nil && now.Sub(g.Active) >= idleLimit {
		delete(s.rooms, c.Room)
		g = nil
	}
	if g != nil && !now.Before(g.End) {
		switch g.Phase {
		case "drawing":
			g.finish()
		case "picking":
			g.pick(0, g.End)
			if !now.Before(g.End) {
				g.finish()
			}
		}
	}
	c.Name = strings.TrimSpace(c.Name)
	entering := c.Action == "create" || c.Action == "join"
	if !roomdb.ValidLogin(c.Name, c.PIN) {
		return fail("请输入用户名和 4 位数字 PIN，用户名最多 24 个字符")
	}
	seat := -1
	var p *player
	if g != nil {
		for i, candidate := range g.Players {
			if strings.ToLower(candidate.Name) == strings.ToLower(c.Name) {
				seat, p = i, candidate
				break
			}
		}
	}
	if p == nil {
		if !entering {
			return fail("房间已失效，请重新加入")
		}
		if g == nil && c.Action == "join" {
			return fail("找不到这个房间，请检查房间码")
		}
		if g != nil && (g.Phase != "waiting" || len(g.Players) >= 12) {
			return fail("游戏已开始或房间已满，请换一个房间")
		}
		var key [24]byte
		if _, err := rand.Read(key[:]); err != nil {
			return fail("暂时无法加入，请重试")
		}
		if g == nil {
			g = &game{Phase: "waiting", Used: map[string]bool{}}
			s.rooms[c.Room] = g
		}
		p = &player{Name: c.Name, Token: hex.EncodeToString(key[:])}
		hash := pinDigest(p.Token, c.PIN)
		p.PINHash = hash[:]
		g.Players = append(g.Players, p)
		g.Active = now
		return map[string]string{"Room": c.Room}
	}
	hash := pinDigest(p.Token, c.PIN)
	if len(p.PINHash) == 0 && c.Action == "join" && subtle.ConstantTimeCompare([]byte(c.Token), []byte(p.Token)) == 1 {
		p.PINHash = hash[:]
	} else {
		attempt := s.attempts[p.Token]
		if !now.Before(attempt.until) {
			attempt = pinAttempts{until: now.Add(time.Minute)}
		}
		if attempt.count >= 5 {
			return fail("PIN 尝试过多，请稍后再试")
		}
		if subtle.ConstantTimeCompare(hash[:], p.PINHash) != 1 {
			if s.attempts == nil {
				s.attempts = map[string]pinAttempts{}
			}
			attempt.count++
			s.attempts[p.Token] = attempt
			return fail("这个昵称的 PIN 不正确")
		}
		delete(s.attempts, p.Token)
	}
	if entering {
		g.Active = now
		return map[string]string{"Room": c.Room}
	}
	if c.Action == "pin" {
		if !roomdb.ValidLogin(c.Name, c.NewPIN) {
			return fail("新 PIN 必须是 4 位数字")
		}
		next := pinDigest(p.Token, c.NewPIN)
		p.PINHash = next[:]
		g.Active = now
		return map[string]string{"Room": c.Room}
	}
	if c.Action == "leave" {
		if g.Phase == "waiting" {
			g.Players = append(g.Players[:seat], g.Players[seat+1:]...)
			g.Active = now
		}
		return map[string]string{"Room": c.Room}
	}
	if c.Action != "state" && c.Round != g.Round {
		return fail("回合已更新")
	}
	switch c.Action {
	case "state":
	case "start":
		if seat != 0 || (g.Phase != "waiting" && g.Phase != "result") || len(g.Players) < 2 {
			return fail("房主可在至少两人时开启下一轮")
		}
		g.start(now)
	case "pick":
		if g.Phase != "picking" || seat != g.Drawer || c.Pick < 0 || c.Pick >= len(g.Choices) {
			return fail("当前无法选词")
		}
		g.pick(c.Pick, now)
	case "stroke", "clear":
		if g.Phase != "drawing" || seat != g.Drawer {
			return fail("当前无法绘画")
		}
		if c.Action == "clear" {
			g.Strokes = nil
			break
		}
		if len(c.Strokes) > 128 || len(g.Strokes)+len(c.Strokes) > 6000 {
			return fail("画笔记录已满")
		}
		for _, line := range c.Strokes {
			if !validStroke(line) {
				return fail("画笔数据无效")
			}
		}
		g.Strokes = append(g.Strokes, c.Strokes...)
	case "guess":
		if g.Phase != "drawing" || seat == g.Drawer || g.Solved[p.Token] {
			return fail("当前无法猜词")
		}
		if c.Guess == g.Answer {
			p.Score++
			g.Solved[p.Token] = true
			if len(g.Solved) == g.Eligible {
				g.finish()
			}
		}
	default:
		return fail("操作无效")
	}
	g.Active = now
	word := ""
	if (g.Phase == "result" || g.Phase == "finished") || (g.Phase == "drawing" && seat == g.Drawer) {
		word = g.Answer
	}
	snapshot := make([]publicPlayer, len(g.Players))
	highest := 0
	for i, p := range g.Players {
		snapshot[i] = publicPlayer{Name: p.Name, Score: p.Score}
		highest = max(highest, p.Score)
	}
	var winners []string
	if g.Phase == "finished" {
		for _, p := range snapshot {
			if p.Score == highest {
				winners = append(winners, p.Name)
			}
		}
	}
	var choices []string
	if g.Phase == "picking" && seat == g.Drawer {
		choices = append(choices, g.Choices...)
	}
	return state{TotalRounds: g.totalRounds(), Winners: winners, Choices: choices, Players: snapshot, Drawer: g.Drawer, Round: g.Round, Characters: utf8.RuneCountInString(g.Answer), Solved: len(g.Solved), Eligible: g.Eligible, Word: word, Phase: g.Phase, End: g.End.UnixMilli(), Strokes: append([]stroke(nil), g.Strokes...), You: seat, Correct: g.Solved[p.Token]}
}

var strokeColor = regexp.MustCompile("^#[0-9a-fA-F]{6}$")

func validStroke(l stroke) bool {
	switch l.Tool {
	case "pen", "eraser", "oil":
	default:
		return false
	}
	switch l.Width {
	case 3, 6, 10, 16, 26:
	default:
		return false
	}
	return strokeColor.MatchString(l.Color) && l.X >= 0 && l.X <= 1 && l.Y >= 0 && l.Y <= 1 && l.U >= 0 && l.U <= 1 && l.V >= 0 && l.V <= 1
}
