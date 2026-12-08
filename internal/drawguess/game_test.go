package drawguess

import (
	"github.com/zpatronus/sidequests/internal/roomdb"
	"path/filepath"
	"testing"
	"time"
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
			return s.apply(command{Room: "TEST", Action: action, Name: name}, now).(map[string]string)["Token"]
		}
		drawer, a, b := join("甲"), join("乙"), join("丙")
		send := func(token, action, guess string, pick int) any {
			return s.apply(command{Room: "TEST", Token: token, Action: action, Round: 1, Guess: guess, Pick: pick}, now)
		}
		started := s.apply(command{Room: "TEST", Token: drawer, Action: "start"}, now).(state)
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
		names := []string{"甲", "乙", "丙", "丁"}[:count]
		tokens := []string{}
		for _, name := range names {
			action := "join"
			if code == "" {
				action = "create"
			}
			result := send(command{Action: action, Name: name}).(map[string]string)
			code = result["Room"]
			tokens = append(tokens, result["Token"])
		}
		total := count
		if count <= 3 {
			total *= 2
		}
		for round := 1; round <= total; round++ {
			phase := send(command{Action: "start", Token: tokens[0], Round: round - 1}).(state)
			drawer := (round - 1) % count
			if phase.Drawer != drawer || phase.TotalRounds != total {
				t.Fatal(phase)
			}
			s.db.Close()
			s = open()
			pick := send(command{Action: "pick", Token: tokens[drawer], Round: round, Pick: 1}).(state)
			if pick.Word == "" {
				t.Fatal(pick)
			}
			for i, token := range tokens {
				if i != drawer {
					send(command{Action: "guess", Round: round, Token: token, Guess: pick.Word})
				}
			}
		}
		result := send(command{Action: "state", Token: tokens[0]}).(state)
		if result.Phase != "finished" || len(result.Winners) != count {
			t.Fatal(result)
		}
		if _, ok := send(command{Action: "start", Token: tokens[0], Round: total}).(state); ok {
			t.Fatal("extra turn permitted")
		}
		s.db.Close()
	}
}
