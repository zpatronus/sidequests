// Package tablegames serves the original Avalon and One Night clients' room protocols.
package tablegames

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zpatronus/sidequests/internal/roomdb"
)

//go:embed rules.json
var ruleData []byte
var rules struct {
	Templates        map[int][]string
	Visible, Avatars map[string][]string
}

func init() {
	if err := json.Unmarshal(ruleData, &rules); err != nil {
		panic(err)
	}
}

type obj = map[string]any
type player struct {
	ID, Avatar, Password, Role string
	Choice                     obj
	Vote, Shot                 *string
	Member, Voted, Ballot      bool
}
type room struct {
	Owner, Phase, Builder string
	Players               []*player
	Board                 map[string]int
	End                   int64
	Center                []string
	History               []obj
}

func (r *room) find(id string) *player {
	for _, p := range r.Players {
		if p.ID == id {
			return p
		}
	}
	return nil
}
func str(v any) string { s, _ := v.(string); return s }
func ok(o obj) obj {
	if o == nil {
		o = obj{}
	}
	o["ok"] = true
	return o
}

type entry struct {
	data  []byte
	until time.Time
}

const lifetime = 15 * time.Minute

type server struct {
	sync.Mutex
	game   string
	db     *roomdb.Store
	memory map[string]entry
	now    func() time.Time
}

func (s *server) sweep() {
	s.Lock()
	defer s.Unlock()
	now := s.now()
	if s.db != nil {
		_ = s.db.Sweep(s.game, now)
		return
	}
	for k, e := range s.memory {
		if !e.until.After(now) {
			delete(s.memory, k)
		}
	}
}
func Handler(ctx context.Context, game string, db *roomdb.Store, files fs.FS) http.Handler {
	s := &server{game: game, db: db, memory: map[string]entry{}, now: time.Now}
	if ctx.Done() != nil {
		go roomdb.Maintain(ctx, time.Minute, s.sweep, nil)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", s.api)
	static := http.FileServer(http.FS(files))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		switch strings.ToLower(path.Ext(r.URL.Path)) {
		case ".svg", ".webp", ".png", ".ico", ".gif", ".jpg", ".jpeg", ".avif":
			if info, err := fs.Stat(files, strings.TrimPrefix(r.URL.Path, "/")); err == nil && info.Mode().IsRegular() {
				w.Header().Set("Cache-Control", "public, max-age=86400")
			}
		}
		if path.Ext(r.URL.Path) == "" {
			r.URL.Path = "/"
		}
		static.ServeHTTP(w, r)
	})
	return mux
}
func (s *server) fail(msg string) obj {
	k := "error"
	if s.game == "avalon" {
		k = "message"
	}
	return obj{"ok": false, k: msg}
}
func (s *server) api(w http.ResponseWriter, req *http.Request) {
	action := strings.Trim(strings.TrimPrefix(req.URL.Path, "/api/"), "/")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if action == "csrf" && req.Method == "GET" {
		var b [32]byte
		rand.Read(b[:])
		token := hex.EncodeToString(b[:])
		cookie := "csrf_" + s.game
		if c, e := req.Cookie(cookie); e == nil && len(c.Value) == 64 {
			token = c.Value
		}
		prefix := map[string]string{"avalon": "/god-of-avalon/", "onenight": "/one-night-werewolf/"}[s.game]
		http.SetCookie(w, &http.Cookie{Name: cookie, Value: token, Path: prefix, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		out := obj{"token": token}
		if s.game == "onenight" {
			out = ok(obj{"csrf_token": token})
		}
		json.NewEncoder(w).Encode(out)
		return
	}
	b := obj{}
	public := req.Method == "GET" && s.game == "avalon" && strings.HasPrefix(action, "room_status/")
	if public {
		b["roomid"] = strings.TrimPrefix(action, "room_status/")
		action = "room_status"
	} else {
		if req.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		c, e := req.Cookie("csrf_" + s.game)
		if e != nil || len(c.Value) != 64 || subtle.ConstantTimeCompare([]byte(c.Value), []byte(req.Header.Get("X-CSRFToken"))) != 1 {
			w.WriteHeader(403)
			return
		}
		if json.NewDecoder(http.MaxBytesReader(w, req.Body, 65536)).Decode(&b) != nil {
			json.NewEncoder(w).Encode(s.fail("bad_request"))
			return
		}
	}
	out, err := s.run(action, b)
	if err != nil {
		w.WriteHeader(503)
		out = s.fail("storage_error")
	}
	json.NewEncoder(w).Encode(out)
}

var roomID = regexp.MustCompile("^[A-Za-z0-9]{1,6}$")
var userID = regexp.MustCompile("^[A-Za-z0-9_]{1,7}$")

func (s *server) run(action string, b obj) (obj, error) {
	s.Lock()
	defer s.Unlock()
	now := s.now()
	id := str(b["roomid"])
	var raw []byte
	var err error
	if s.db != nil {
		raw, err = s.db.ReadActive(s.game, id, now)
		if err != nil {
			return nil, err
		}
	} else if e := s.memory[id]; e.until.After(now) {
		raw = e.data
	} else {
		delete(s.memory, id)
	}
	r := room{Phase: "waiting", History: []obj{}}
	if raw != nil {
		if err = json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
	}
	out := s.dispatch(&r, raw != nil, action, b, now)
	if out["ok"] != true || action == "room_status" {
		return out, nil
	}
	if raw == nil {
		count := 0
		if s.db != nil {
			count, err = s.db.CountActive(s.game, now)
			if err != nil {
				return nil, err
			}
		} else {
			for _, room := range s.memory {
				if room.until.After(now) {
					count++
				}
			}
		}
		if count >= roomdb.MaxActiveRooms {
			return s.fail("room_limit"), nil
		}
	}
	next, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	until := now.Add(lifetime)
	if s.db == nil {
		s.memory[id] = entry{next, until}
	} else if bytes.Equal(raw, next) {
		err = s.db.Touch(s.game, id, until)
	} else {
		err = s.db.Save(s.game, id, until, json.RawMessage(next))
	}
	return out, err
}
func (s *server) dispatch(r *room, exists bool, a string, b obj, now time.Time) obj {
	av := s.game == "avalon"
	id, u, pw, avatar := str(b["roomid"]), str(b["userid"]), str(b["userpsw"]), str(b["avatar"])
	status := "started"
	if r.Phase == "waiting" {
		status = "waiting"
	}
	if a == "room_status" {
		if !exists {
			return s.fail("room_not_found")
		}
		return ok(obj{"status": status})
	}
	if av && a == "create_room" {
		switch {
		case id == "":
			return s.fail("roomid_empty")
		case len(id) > 6:
			return s.fail("roomid_long")
		case !roomID.MatchString(id):
			return s.fail("bad_roomid")
		case exists:
			return s.fail("roomid_taken")
		}
		return ok(nil)
	}
	enter := a == "create_room" || a == "create_or_join_room" || a == "join_room"
	for _, v := range []struct {
		valid bool
		msg   string
	}{{roomID.MatchString(id), "bad_roomid"}, {userID.MatchString(u), "bad_userid"}, {roomID.MatchString(pw), "bad_password"}} {
		if !v.valid {
			if !av {
				return s.fail("bad_request")
			}
			if enter {
				return s.fail(v.msg)
			}
			return s.fail("bad_credentials")
		}
	}
	hash := sha256.Sum256([]byte(s.game + "\x00" + id + "\x00" + u + "\x00" + pw))
	pass := hex.EncodeToString(hash[:])
	p := r.find(u)
	avatars := rules.Avatars[s.game]
	if enter {
		if a == "create_room" && exists {
			return s.fail("roomid_taken")
		}
		if !exists && a == "join_room" {
			return s.fail("room_not_found")
		}
		created := p == nil
		if created {
			if status != "waiting" {
				return s.fail("room_started")
			}
			if len(r.Players) >= 10 {
				return s.fail("room_full")
			}
			if !slices.Contains(avatars, avatar) {
				avatar = avatars[0]
			}
			p = &player{ID: u, Password: pass, Avatar: avatar, Choice: obj{}}
			r.Players = append(r.Players, p)
			if !exists && !av {
				r.Owner = u
				r.Board = initialBoard(b["board"])
			}
		} else if p.Password != pass {
			return s.fail("wrong_password")
		}
		if av {
			return ok(obj{"created": created, "avatar": p.Avatar, "roomstatus": status})
		}
		if a == "create_room" {
			return ok(obj{"avatar": p.Avatar})
		}
		r.advanceNight(now)
		out := r.nightStatus(p, now)
		out["avatar"] = p.Avatar
		return out
	}
	if !exists && !av {
		return s.fail("room_not_found")
	}
	if p == nil || p.Password != pass {
		return s.fail("bad_credentials")
	}
	if a == "set_avatar" {
		if !slices.Contains(avatars, avatar) {
			if av {
				return s.fail("bad_avatar")
			}
			return s.fail("bad_request")
		}
		if status != "waiting" {
			return s.fail("not_waiting")
		}
		p.Avatar = avatar
		if av {
			return ok(obj{"avatar": avatar, "avatars": r.avatars()})
		}
		return r.nightStatus(p, now)
	}
	if av {
		return s.avalon(r, p, a, b)
	}
	return s.night(r, p, a, b, now)
}
func (r *room) avatars() map[string]string {
	v := map[string]string{}
	for _, p := range r.Players {
		v[p.ID] = p.Avatar
	}
	return v
}
