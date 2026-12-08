package tablegames

import (
	"math/rand/v2"
	"slices"
)

func shuffle[T any](v []T) { rand.Shuffle(len(v), func(i, j int) { v[i], v[j] = v[j], v[i] }) }
func (s *server) avalon(r *room, p *player, a string, b obj) obj {
	users, members := []string{}, []string{}
	for _, v := range r.Players {
		users = append(users, v.ID)
		if v.Member {
			members = append(members, v.ID)
		}
	}
	rounds := map[string]int{"build": 1, "quest": 1}
	for _, v := range r.History {
		rounds[str(v["kind"])]++
	}
	if a == "history" {
		return ok(obj{"votes": r.History, "avatars": r.avatars()})
	}
	if a == "waiting_room" {
		status := "started"
		if r.Phase == "waiting" {
			status = "waiting"
		}
		return ok(obj{"users": users, "avatars": r.avatars(), "roomstatus": status})
	}
	if a == "start_game" {
		if r.Phase != "waiting" {
			return s.fail("already_started")
		}
		deck := slices.Clone(rules.Templates[len(users)])
		if len(deck) == 0 {
			return s.fail("bad_players_count")
		}
		shuffle(deck)
		for i, v := range r.Players {
			v.Role = deck[i]
		}
		r.Phase = "normal"
		return ok(nil)
	}
	if r.Phase == "waiting" {
		return s.fail("not_started")
	}
	switch a {
	case "my_role":
		seen := []string{}
		avatars := map[string]string{}
		for _, v := range r.Players {
			if v != p && slices.Contains(rules.Visible[p.Role], v.Role) {
				seen = append(seen, v.ID)
				avatars[v.ID] = v.Avatar
			}
		}
		return ok(obj{"role": p.Role, "users": seen, "avatars": avatars})
	case "room_state":
		return ok(obj{"phase": r.Phase, "team_builder": r.Builder, "members": members, "on_vote": p.Member, "voted": p.Voted, "build_round": rounds["build"], "quest_round": rounds["quest"]})
	case "build_team":
		if r.Phase != "normal" {
			return s.fail("vote_in_progress")
		}
		ids, _ := b["members"].([]any)
		if len(ids) < 2 {
			return s.fail("team_too_small")
		}
		chosen := map[string]bool{}
		for _, id := range ids {
			v := str(id)
			if chosen[v] {
				return s.fail("dup_members")
			}
			if r.find(v) == nil {
				return s.fail("member_not_found")
			}
			chosen[v] = true
		}
		for _, v := range r.Players {
			v.Member = chosen[v.ID]
			v.Voted = false
		}
		r.Builder = p.ID
		r.Phase = "build"
		return ok(nil)
	case "vote":
		if r.Phase == "normal" {
			return s.fail("no_vote")
		}
		if p.Voted {
			return s.fail("already_voted")
		}
		p.Voted = true
		p.Ballot = true
		if v, has := b["choice"]; has {
			p.Ballot = v == true
		}
		ballots := []obj{}
		agree := 0
		for _, v := range r.Players {
			if r.Phase == "quest" && !v.Member {
				continue
			}
			if !v.Voted {
				return ok(nil)
			}
			ballots = append(ballots, obj{"userid": v.ID, "choice": v.Ballot})
			if v.Ballot {
				agree++
			}
		}
		disagree := len(ballots) - agree
		r.History = append(r.History, obj{"kind": r.Phase, "round_no": rounds[r.Phase], "builder": r.Builder, "members": members, "agree": agree, "disagree": disagree, "ballots": ballots})
		if r.Phase == "build" && agree > disagree {
			r.Phase = "quest"
			for _, v := range r.Players {
				v.Voted = false
			}
		} else {
			r.Phase = "normal"
		}
		return ok(nil)
	}
	return s.fail("bad_request")
}
