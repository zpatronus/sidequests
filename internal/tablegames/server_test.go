package tablegames

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zpatronus/sidequests/internal/roomdb"
)

func request(t *testing.T, s *server, action, id string, params obj) obj {
	t.Helper()
	b := obj{"roomid": "aA", "userid": id, "userpsw": "0123"}
	for k, v := range params {
		b[k] = v
	}
	out, err := s.run(action, b)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func requireOK(t *testing.T, out obj) obj {
	t.Helper()
	if out["ok"] != true {
		t.Fatal(out)
	}
	return out
}

func TestConcurrentJoinsVotesAndExpiry(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		t.Run(fmt.Sprint("sqlite=", persistent), func(t *testing.T) {
			now := time.Now()
			s := &server{game: "avalon", memory: map[string]entry{}, now: func() time.Time { return now }}
			file := filepath.Join(t.TempDir(), "games.db")
			open := func() *roomdb.Store {
				db, err := roomdb.Open(file)
				if err != nil {
					t.Fatal(err)
				}
				return db
			}
			if persistent {
				s.db = open()
				defer func() { s.db.Close() }()
			}
			parallel := func(action string) {
				var wg sync.WaitGroup
				for i := range 5 {
					wg.Add(1)
					go func() { defer wg.Done(); requireOK(t, request(t, s, action, fmt.Sprint(i), nil)) }()
				}
				wg.Wait()
			}
			parallel("create_or_join_room")
			requireOK(t, request(t, s, "start_game", "3", nil))
			requireOK(t, request(t, s, "build_team", "4", obj{"members": []any{"1", "2"}}))
			parallel("vote")
			for _, id := range []string{"1", "2"} {
				requireOK(t, request(t, s, "vote", id, nil))
			}
			if persistent {
				s.db.Close()
				s.db = open()
			}
			history := requireOK(t, request(t, s, "history", "2", nil))["votes"].([]obj)
			if len(history) != 2 || history[0]["kind"] != "build" || history[1]["kind"] != "quest" {
				t.Fatal(history)
			}
			now = now.Add(14 * time.Minute)
			requireOK(t, request(t, s, "room_state", "1", nil))
			now = now.Add(14 * time.Minute)
			requireOK(t, request(t, s, "room_status", "", nil))
			if out := request(t, s, "join_room", "1", obj{"userpsw": "bad"}); out["message"] != "wrong_password" {
				t.Fatal(out)
			}
			now = now.Add(time.Minute)
			if out := request(t, s, "room_status", "", nil); out["message"] != "room_not_found" {
				t.Fatal(out)
			}
			s.sweep()
			if s.db == nil && len(s.memory) != 0 {
				t.Fatal("expired room retained")
			}
			requireOK(t, request(t, s, "create_room", "", nil))
		})
	}
}

func TestNightPrivateRevealAndResult(t *testing.T) {
	now := time.Now()
	s := &server{game: "onenight", now: func() time.Time { return now }, memory: map[string]entry{}}
	for _, id := range []string{"A", "B", "C"} {
		requireOK(t, request(t, s, "create_or_join_room", id, nil))
	}
	requireOK(t, request(t, s, "set_board", "A", obj{"board": obj{"villager": float64(6)}}))
	requireOK(t, request(t, s, "start_game", "A", nil))
	if out := request(t, s, "join_room", "B", nil); out["phase"] != "op" {
		t.Fatal(out)
	}
	if out := request(t, s, "join_room", "D", nil); out["error"] != "room_started" {
		t.Fatal(out)
	}
	now = now.Add(time.Minute)
	out := requireOK(t, request(t, s, "room_state", "A", nil))
	if out["phase"] != "reveal" || out["players"] != nil {
		t.Fatal(out)
	}
	for _, id := range []string{"A", "B", "C"} {
		requireOK(t, request(t, s, "reveal", id, nil))
		requireOK(t, request(t, s, "vote", id, obj{"target": ""}))
	}
	out = requireOK(t, request(t, s, "result", "C", nil))
	if len(out["players"].([]obj)) != 3 {
		t.Fatal(out)
	}
}

func TestActiveRoomLimit(t *testing.T) {
	for _, game := range []string{"onenight", "avalon"} {
		for _, persistent := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/sqlite=%t", game, persistent), func(t *testing.T) {
				now := time.Now()
				s := &server{game: game, memory: map[string]entry{}, now: func() time.Time { return now }}
				if persistent {
					db, err := roomdb.Open(filepath.Join(t.TempDir(), "rooms.sqlite3"))
					if err != nil {
						t.Fatal(err)
					}
					defer db.Close()
					s.db = db
				}
				for i := range roomdb.MaxActiveRooms {
					requireOK(t, request(t, s, "create_or_join_room", "host", obj{"roomid": fmt.Sprint(i)}))
				}
				out := request(t, s, "create_or_join_room", "host", obj{"roomid": "extra"})
				if out["error"] != "room_limit" && out["message"] != "room_limit" {
					t.Fatal(out)
				}
				requireOK(t, request(t, s, "create_or_join_room", "guest", obj{"roomid": "0"}))
				now = now.Add(lifetime)
				requireOK(t, request(t, s, "create_or_join_room", "host", obj{"roomid": "extra"}))
			})
		}
	}
}
