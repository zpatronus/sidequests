package drawguess

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zpatronus/sidequests/internal/roomdb"
)

func TestWordChoiceAndScoring(t *testing.T) {
	if len(bank) != 10000 {
		t.Fatalf("word count: %d", len(bank))
	}
	seen := map[string]bool{}
	for _, word := range bank {
		if seen[word] || !chinese.MatchString(word) || word == "婊子" {
			t.Fatalf("invalid word: %q", word)
		}
		seen[word] = true
	}
	for _, all := range []bool{false, true} {
		s := &server{rooms: map[string]*game{}}
		now := time.Now()
		join := func(name string) string {
			action := "join"
			if s.rooms["TEST"] == nil {
				action = "create"
			}
			if result := s.apply(command{Room: "TEST", Action: action, Name: name, PIN: "0123"}, now).(map[string]string); result["Room"] != "TEST" || result["Token"] != "" {
				t.Fatal(result)
			}
			return name
		}
		drawer, a, b := join("甲"), join("乙"), join("丙")
		send := func(name, action, guess string, pick int) any {
			return s.apply(command{Room: "TEST", Name: name, PIN: "0123", Action: action, Round: 1, Guess: guess, Pick: pick}, now)
		}
		started := s.apply(command{Room: "TEST", Name: drawer, PIN: "0123", Action: "start"}, now).(state)
		if len(started.Choices) != 4 || started.Word != "" {
			t.Fatal(started)
		}
		observer := send(a, "state", "", 0).(state)
		if len(observer.Choices) != 0 || observer.Word != "" {
			t.Fatal(observer)
		}
		if _, ok := send(a, "pick", "", 2).(state); ok {
			t.Fatal("guesser picked word")
		}
		answer := send(drawer, "pick", "", 2).(state).Word
		if answer != started.Choices[2] {
			t.Fatal(answer)
		}
		guess := send(a, "guess", answer+" ", 0).(state)
		if guess.Correct || guess.Word != "" || guess.Characters == 0 {
			t.Fatal(guess)
		}
		send(a, "guess", answer, 0)
		if all {
			send(b, "guess", answer, 0)
		} else {
			now = now.Add(roundLimit)
		}
		end := send(drawer, "state", "", 0).(state)
		want := 1
		if all {
			want = 0
		}
		if end.Phase != "result" || end.Word != answer || end.Players[0].Score != want || end.Players[1].Score != 1 {
			t.Fatal(end)
		}
	}
}

func TestMatchSurvivesRestart(t *testing.T) {
	for _, count := range []int{2, 3, 4} {
		path := filepath.Join(t.TempDir(), "rooms.sqlite3")
		open := func() *server {
			db, err := roomdb.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			return &server{db: db, rooms: map[string]*game{}}
		}
		s := open()
		now := time.Now()
		code := ""
		send := func(c command) any {
			c.Room = code
			out, err := s.update(c, now)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
		names := []string{"Alice", "乙", "丙", "丁"}[:count]
		for _, name := range names {
			action := "join"
			if code == "" {
				action = "create"
			}
			result := send(command{Action: action, Name: name, PIN: "0123"}).(map[string]string)
			code = result["Room"]
		}
		total := count
		if count <= 3 {
			total *= 2
		}
		for round := 1; round <= total; round++ {
			phase := send(command{Action: "start", Name: names[0], PIN: "0123", Round: round - 1}).(state)
			drawer := (round - 1) % count
			if phase.Drawer != drawer || phase.TotalRounds != total {
				t.Fatal(phase)
			}
			s.db.Close()
			s = open()
			if round == 1 {
				if result := send(command{Action: "join", Name: names[0], PIN: "4321"}).(map[string]string); result["Error"] == "" {
					t.Fatal(result)
				}
				if result := send(command{Action: "join", Name: names[0], PIN: "0123"}).(map[string]string); result["Room"] != code || result["Token"] != "" {
					t.Fatal(result)
				}
			}
			pick := send(command{Action: "pick", Name: names[drawer], PIN: "0123", Round: round, Pick: 1}).(state)
			if pick.Word == "" {
				t.Fatal(pick)
			}
			for i, name := range names {
				if i != drawer {
					send(command{Action: "guess", Round: round, Name: name, PIN: "0123", Guess: pick.Word})
				}
			}
		}
		result := send(command{Action: "state", Name: names[0], PIN: "0123"}).(state)
		if result.Phase != "finished" || len(result.Winners) != count {
			t.Fatal(result)
		}
		if _, ok := send(command{Action: "start", Name: names[0], PIN: "0123", Round: total}).(state); ok {
			t.Fatal("extra turn permitted")
		}
		s.db.Close()
	}
}

func TestLegacySeatUpgradesToPIN(t *testing.T) {
	now := time.Now()
	s := &server{rooms: map[string]*game{"TEST": {Phase: "waiting", Active: now, Players: []*player{{Name: "Alice", Token: "old-token"}}}}}
	login := s.apply(command{Action: "join", Room: "TEST", Name: "Alice", PIN: "0123", Token: "old-token"}, now).(map[string]string)
	if login["Room"] != "TEST" || login["Token"] != "" {
		t.Fatal(login)
	}
	if _, ok := s.apply(command{Action: "state", Room: "TEST", Token: "old-token"}, now).(state); ok {
		t.Fatal("legacy token authenticated gameplay")
	}
	if _, ok := s.apply(command{Action: "state", Room: "TEST", Name: "ALICE", PIN: "0123"}, now).(state); !ok {
		t.Fatal("PIN failed after migration")
	}
	if result := s.apply(command{Action: "pin", Room: "TEST", Name: "Alice", PIN: "0123", NewPIN: "9876"}, now).(map[string]string); result["Room"] != "TEST" {
		t.Fatal(result)
	}
	if _, ok := s.apply(command{Action: "state", Room: "TEST", Name: "Alice", PIN: "0123"}, now).(state); ok {
		t.Fatal("old PIN still works")
	}
	if _, ok := s.apply(command{Action: "state", Room: "TEST", Name: "alice", PIN: "9876"}, now).(state); !ok {
		t.Fatal("new PIN failed")
	}

}

func TestActiveRoomLimit(t *testing.T) {
	now := time.Now()
	s := &server{rooms: map[string]*game{}}
	act := func(c command) map[string]string {
		t.Helper()
		out, err := s.update(c, now)
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]string)
	}
	create := command{Action: "create", Name: "Host", PIN: "1234"}
	first := act(create)["Room"]
	if first == "" {
		t.Fatal("first room was not created")
	}
	for i := 1; i < roomdb.MaxActiveRooms; i++ {
		if out := act(create); out["Room"] == "" {
			t.Fatal(out)
		}
	}
	if out := act(create); out["Error"] == "" {
		t.Fatal(out)
	}
	if out := act(command{Action: "join", Room: first, Name: "Guest", PIN: "2345"}); out["Room"] != first {
		t.Fatal(out)
	}
	now = now.Add(idleLimit)
	if out := act(create); out["Room"] == "" {
		t.Fatal(out)
	}
}
