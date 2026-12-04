package soup

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"io"
	"io/fs"
	mathrand "math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed web/* turtle.csv
var assets embed.FS

const questionLimit = 100

type story struct {
	Surface string `json:"汤面"`
	Answer  string `json:"汤底"`
}

type game struct {
	Puzzle  int       `json:"p"`
	Expires time.Time `json:"e"`
	History []message `json:"h"`
	Outcome string    `json:"o,omitempty"`
}

type view struct {
	Token   string    `json:"token"`
	Surface string    `json:"surface"`
	History []message `json:"history"`
	Limit   int       `json:"limit"`
	Outcome string    `json:"outcome,omitempty"`
	Answer  string    `json:"answer,omitempty"`
}

type server struct {
	stories []story
	cipher  cipher.AEAD
	slots   chan struct{}
	judge   func(context.Context, []message) (ruling, error)
}

func storiesFrom(r io.Reader) ([]story, error) {
	records, err := csv.NewReader(r).ReadAll()
	if err != nil {
		return nil, err
	}
	var stories []story
	for i, row := range records {
		if i == 0 || len(row) != 2 {
			continue
		}
		surface, answer := strings.TrimSpace(row[0]), strings.TrimSpace(row[1])
		if surface != "" && answer != "" {
			stories = append(stories, story{surface, answer})
		}
	}
	return stories, nil
}

func gameCipher(secret string, keys []string) cipher.AEAD {
	if secret == "" && len(keys) == 0 {
		return nil
	}
	fallback := []string(nil)
	if secret == "" {
		fallback = slices.Clone(keys)
		slices.Sort(fallback)
	}
	material, _ := json.Marshal([]any{secret, fallback})
	key := sha256.Sum256(append([]byte("sidequests soup game v1\x00"), material...))
	block, _ := aes.NewCipher(key[:])
	box, _ := cipher.NewGCMWithRandomNonce(block)
	return box
}

func Handler(rawKeys, secret string) http.Handler {
	keys := parseKeys(rawKeys)
	provider := &groq{keys: keys, endpoint: "https://api.groq.com/openai/v1/chat/completions", client: &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, now: time.Now, until: make(map[pair]time.Time)}
	f, err := assets.Open("turtle.csv")
	if err != nil {
		panic(err)
	}
	defer f.Close()
	stories, err := storiesFrom(f)
	if err != nil {
		panic(err)
	}
	s := &server{stories: stories, slots: make(chan struct{}, 8)}
	if len(keys) > 0 {
		s.cipher = gameCipher(secret, keys)
		s.judge = provider.judge
	}
	return s.handler()
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(assets, "web")
	files := http.FileServer(http.FS(static))
	for _, path := range []string{"/{$}", "/app.js", "/style.css"} {
		mux.Handle("GET "+path, files)
	}
	mux.HandleFunc("POST /api/start", s.start)
	mux.HandleFunc("POST /api/game", s.play)
	mux.HandleFunc("POST /api/chat", s.play)
	mux.HandleFunc("POST /api/surrender", s.play)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		mux.ServeHTTP(w, r)
	})
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, status int, message string) {
	respond(w, status, map[string]string{"error": message})
}

func (s *server) respondGame(w http.ResponseWriter, status int, g game) {
	data, err := json.Marshal(g)
	if err != nil {
		fail(w, 500, "无法保存游戏进度。")
		return
	}
	v := view{
		Token:   base64.RawURLEncoding.EncodeToString(s.cipher.Seal(nil, nil, data, nil)),
		Surface: s.stories[g.Puzzle].Surface, History: g.History, Limit: questionLimit, Outcome: g.Outcome,
	}
	if g.Outcome != "" {
		v.Answer = s.stories[g.Puzzle].Answer
	}
	respond(w, status, v)
}

func (s *server) start(w http.ResponseWriter, r *http.Request) {
	if s.cipher == nil || len(s.stories) == 0 {
		fail(w, 503, "主持人暂不可用，请稍后再试。")
		return
	}
	puzzle := mathrand.IntN(len(s.stories))
	s.respondGame(w, 201, game{Puzzle: puzzle, Expires: time.Now().Add(6 * time.Hour)})
}

func (s *server) readGame(token string) (game, bool) {
	var g game
	if s.cipher == nil {
		return g, false
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return g, false
	}
	data, err := s.cipher.Open(nil, nil, ciphertext, nil)
	if err != nil {
		return g, false
	}
	if json.Unmarshal(data, &g) != nil || g.Puzzle < 0 || g.Puzzle >= len(s.stories) || !time.Now().Before(g.Expires) {
		return game{}, false
	}
	return g, true
}

func (s *server) play(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Token    string
		Question string
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		fail(w, 400, "请提交有效的请求。")
		return
	}
	g, ok := s.readGame(input.Token)
	if !ok {
		fail(w, 404, "这局游戏已失效，请开一碗新汤。")
		return
	}
	if g.Outcome != "" || r.URL.Path == "/api/game" {
		s.respondGame(w, 200, g)
		return
	}
	if r.URL.Path == "/api/surrender" {
		g.Outcome = "revealed"
		s.respondGame(w, 200, g)
		return
	}
	question := strings.TrimSpace(input.Question)
	if question == "" || utf8.RuneCountInString(question) > 240 {
		fail(w, 400, "问题需在 1 到 240 字之间。")
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		fail(w, 503, "主持人正忙，请稍后再试。")
		return
	}
	facts, _ := json.Marshal(s.stories[g.Puzzle])
	// Limit the prompt size without removing anything from the player's transcript.
	first, budget := len(g.History), 4500
	for first >= 2 {
		cost := len(g.History[first-2].Content) + len(g.History[first-1].Content) + 64
		if cost > budget {
			break
		}
		first -= 2
		budget -= cost
	}
	messages := make([]message, 0, len(g.History)-first+2)
	messages = append(messages, message{"system", hostPrompt + "\n\n本局权威资料：\n" + string(facts)})
	messages = append(messages, g.History[first:]...)
	messages = append(messages, message{"user", question})
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	verdict, err := s.judge(ctx, messages)
	if err == nil && verdict.Verdict == "solved" {
		review := []message{{"system", victoryPrompt + "\n\n本局权威资料：\n" + string(facts)}}
		for _, entry := range messages[1:] {
			if entry.Role == "user" {
				review = append(review, entry)
			}
		}
		var checked ruling
		checked, err = s.judge(ctx, review)
		if checked.Verdict != "solved" {
			verdict.Verdict = "partial"
		}
	}
	if err != nil {
		fail(w, 503, "主持人暂时无法回答。这次提问不计入次数，请稍后重试。")
		return
	}
	reply := verdictReplies[verdict.Verdict]
	if verdict.Verdict == "solved" {
		g.Outcome = "solved"
	} else if len(g.History)/2+1 >= questionLimit {
		g.Outcome = "limit"
	}
	g.History = append(g.History, message{"user", question}, message{"assistant", reply})
	s.respondGame(w, 200, g)
}
