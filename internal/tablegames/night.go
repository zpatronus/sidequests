package tablegames

import (
	"math/rand/v2"
	"slices"
	"time"
)

var standard = map[string]int{"werewolf": 2, "villager": 2, "robber": 1, "troublemaker": 1, "seer": 1, "insomniac": 1, "minion": 1, "drunk": 0, "hunter": 0}

func boardShape(v any) map[string]int {
	m, yes := v.(map[string]any)
	if !yes {
		return nil
	}
	out := map[string]int{}
	for k, x := range m {
		n, numeric := x.(float64)
		_, known := standard[k]
		if !numeric || !known || n < 0 || n > 2147483647 || n != float64(int(n)) {
			return nil
		}
		out[k] = int(n)
	}
	return out
}
func size(b map[string]int) int {
	n := 0
	for _, i := range b {
		n += i
	}
	return n
}
func legal(b map[string]int, n int) bool {
	return n >= 3 && n <= 10 && size(b) == n+3 && b["robber"] <= 1 && b["drunk"] <= 1 && b["troublemaker"] <= 1
}
func initialBoard(v any) map[string]int {
	b := boardShape(v)
	if legal(b, size(b)-3) {
		return b
	}
	return standard
}
func (r *room) wolves() []string {
	v := []string{}
	for _, p := range r.Players {
		if p.Role == "werewolf" {
			v = append(v, p.ID)
		}
	}
	return v
}
func (r *room) action(p *player) string {
	switch p.Role {
	case "werewolf":
		if len(r.wolves()) != 1 {
			return ""
		}
	case "seer", "robber", "troublemaker", "drunk":
	default:
		return ""
	}
	return p.Role
}

var centers = []string{"center_0", "center_1", "center_2"}

func (r *room) valid(p *player, c obj) bool {
	role := r.action(p)
	kind := str(c["type"])
	target, other := str(c["target"]), str(c["target2"])
	if role == "werewolf" && kind == "wolf" {
		kind = "werewolf"
	}
	if role == "" || kind != role {
		return false
	}
	switch role {
	case "werewolf", "drunk":
		return len(c) == 2 && slices.Contains(centers, target)
	case "seer":
		if picks, yes := c["center_picks"].([]any); yes {
			if len(c) != 2 || len(picks) != 2 {
				return false
			}
			a, ya := picks[0].(float64)
			b, yb := picks[1].(float64)
			return ya && yb && a != b && (a == 0 || a == 1 || a == 2) && (b == 0 || b == 1 || b == 2)
		}
	case "troublemaker":
		return len(c) == 3 && other != target && other != p.ID && r.find(other) != nil && target != p.ID && r.find(target) != nil
	}
	return len(c) == 2 && target != p.ID && r.find(target) != nil
}
func (r *room) fallback(p *player) obj {
	others := []string{}
	for _, v := range r.Players {
		if v != p {
			others = append(others, v.ID)
		}
	}
	shuffle(others)
	switch r.action(p) {
	case "seer":
		picks := []any{float64(0), float64(1), float64(2)}
		shuffle(picks)
		return obj{"type": "seer", "center_picks": picks[:2]}
	case "troublemaker":
		return obj{"type": p.Role, "target": others[0], "target2": others[1]}
	case "robber":
		return obj{"type": p.Role, "target": others[0]}
	case "drunk", "werewolf":
		kind := p.Role
		if kind == "werewolf" {
			kind = "wolf"
		}
		return obj{"type": kind, "target": centers[rand.IntN(3)]}
	}
	return obj{}
}
func (r *room) cards() map[string]string {
	v := map[string]string{}
	for _, p := range r.Players {
		v[p.ID] = p.Role
	}
	for _, role := range []string{"robber", "troublemaker", "drunk"} {
		for _, p := range r.Players {
			if p.Role != role {
				continue
			}
			t := str(p.Choice["target"])
			switch role {
			case "robber":
				v[p.ID], v[t] = v[t], v[p.ID]
			case "troublemaker":
				u := str(p.Choice["target2"])
				v[u], v[t] = v[t], v[u]
			case "drunk":
				v[p.ID] = r.Center[slices.Index(centers, t)]
			}
		}
	}
	return v
}
func (r *room) shots() (executed, hunters []string, needed bool) {
	executed, hunters = []string{}, []string{}
	counts := map[string]int{}
	order := []string{}
	for _, p := range r.Players {
		if p.Vote != nil && *p.Vote != "" {
			u := *p.Vote
			if counts[u] == 0 {
				order = append(order, u)
			}
			counts[u]++
		}
	}
	high := 0
	for _, n := range counts {
		high = max(high, n)
	}
	cards := r.cards()
	enemy := ""
	for _, role := range cards {
		if role == "werewolf" {
			enemy = role
			break
		}
		if role == "minion" {
			enemy = role
		}
	}
	for _, u := range order {
		if counts[u] == high {
			executed = append(executed, u)
		}
	}
	deadEnemy := false
	for _, p := range r.Players {
		if !slices.Contains(executed, p.ID) {
			continue
		}
		if cards[p.ID] == enemy {
			deadEnemy = true
		}
		if cards[p.ID] == "hunter" {
			hunters = append(hunters, p.ID)
			if p.Shot == nil {
				needed = true
			} else if cards[*p.Shot] == enemy {
				deadEnemy = true
			}
		}
	}
	return executed, hunters, needed && enemy != "" && !deadEnemy
}
func (r *room) advanceNight(now time.Time) {
	if r.Phase == "op" && now.UnixMilli() >= r.End {
		for _, p := range r.Players {
			if !r.valid(p, p.Choice) {
				p.Choice = r.fallback(p)
			}
		}
		r.Phase = "reveal"
	}
	if r.Phase == "reveal" || r.Phase == "shoot" {
		for _, p := range r.Players {
			if p.Vote == nil {
				return
			}
		}
		_, _, more := r.shots()
		if more {
			r.Phase = "shoot"
		} else {
			r.Phase = "result"
		}
	}
}
func (r *room) info(p *player) obj {
	c := p.Choice
	t := str(c["target"])
	switch p.Role {
	case "werewolf", "minion":
		team := []string{}
		for _, u := range r.wolves() {
			if u != p.ID {
				team = append(team, u)
			}
		}
		o := obj{"teammates": team}
		if p.Role == "werewolf" && len(team) == 0 {
			o["target"] = t
			o["peek"] = r.Center[slices.Index(centers, t)]
		}
		return o
	case "seer":
		if picks, yes := c["center_picks"].([]any); yes {
			peek := []string{}
			for _, v := range picks {
				peek = append(peek, r.Center[int(v.(float64))])
			}
			return obj{"center_picks": picks, "peeked": peek}
		}
		return obj{"target": t, "peeked": []string{r.find(t).Role}}
	case "robber":
		return obj{"target": t, "new_role": r.find(t).Role}
	case "drunk":
		return obj{"target": t}
	case "troublemaker":
		return obj{"target": t, "target2": c["target2"]}
	case "insomniac":
		return obj{"final_role": r.cards()[p.ID]}
	}
	return obj{}
}
func (r *room) users() []obj {
	v := []obj{}
	for _, p := range r.Players {
		v = append(v, obj{"userid": p.ID, "avatar": p.Avatar})
	}
	return v
}
func (r *room) nightStatus(p *player, now time.Time) obj {
	o := obj{"phase": r.Phase}
	switch r.Phase {
	case "waiting":
		o = obj{"phase": "waiting", "users": r.users(), "userCount": len(r.Players), "host": r.Owner, "is_owner": p.ID == r.Owner, "board": r.Board}
	case "op":
		n := 0
		for _, v := range r.Players {
			if len(v.Choice) > 0 {
				n++
			}
		}
		o = obj{"phase": "op", "role": p.Role, "requires_action": r.action(p) != "", "my_choice": p.Choice, "submitted": len(p.Choice) > 0, "submitted_count": n, "total_count": len(r.Players), "deadline_ms": max(0, r.End-now.UnixMilli()), "op_end_time_ms": r.End, "users": r.users()}
	case "reveal":
		o["voted"] = p.Vote != nil
		o["vote_target"] = p.Vote
	case "shoot":
		e, h, _ := r.shots()
		votes := []obj{}
		for _, v := range r.Players {
			votes = append(votes, obj{"userid": v.ID, "target": v.Vote})
		}
		o = obj{"phase": "shoot", "can_shoot": slices.Contains(h, p.ID), "shot_target": p.Shot, "night": obj{"role": p.Role, "info": r.info(p)}, "votes": votes, "executed": e, "hunters": h, "users": r.users()}
	}
	return ok(o)
}
func (s *server) night(r *room, p *player, a string, b obj, now time.Time) obj {
	switch a {
	case "room_state":
		r.advanceNight(now)
	case "start_game", "set_board":
		if r.Owner != p.ID {
			return s.fail("not_host")
		}
		if r.Phase != "waiting" {
			return s.fail("not_waiting")
		}
		if a == "set_board" {
			v := boardShape(b["board"])
			if v == nil {
				return s.fail("bad_board")
			}
			r.Board = v
			return ok(obj{"board": v})
		}
		n := len(r.Players)
		if n < 3 || n > 10 {
			return s.fail("bad_players_count")
		}
		if !legal(r.Board, n) {
			return s.fail("bad_board")
		}
		deck := []string{}
		for role, count := range r.Board {
			for range count {
				deck = append(deck, role)
			}
		}
		shuffle(deck)
		r.Center = deck[:3]
		for i, v := range r.Players {
			v.Role = deck[i+3]
		}
		r.End = now.Add(time.Minute).UnixMilli()
		r.Phase = "op"
	case "night_action":
		r.advanceNight(now)
		if r.Phase == "op" {
			c, _ := b["choice"].(map[string]any)
			if !r.valid(p, c) {
				return s.fail("bad_choice")
			}
			p.Choice = c
		}
	case "reveal":
		if r.Phase != "reveal" {
			return s.fail("not_in_reveal")
		}
		return ok(obj{"phase": "reveal", "roomid": b["roomid"], "user_count": len(r.Players), "board": r.Board, "me": obj{"userid": p.ID, "avatar": p.Avatar}, "role": p.Role, "info": r.info(p), "voted": p.Vote != nil, "users": r.users()})
	case "vote":
		if r.Phase != "reveal" {
			return s.fail("not_in_reveal")
		}
		target, is := b["target"].(string)
		if (!is && b["target"] != nil) || target == p.ID || (target != "" && r.find(target) == nil) {
			return s.fail("bad_target")
		}
		if p.Vote != nil {
			return s.fail("already_voted")
		}
		p.Vote = &target
		r.advanceNight(now)
	case "hunter_shot":
		if r.Phase != "shoot" {
			return s.fail("not_in_shoot")
		}
		e, h, _ := r.shots()
		if !slices.Contains(h, p.ID) {
			return s.fail("not_hunter")
		}
		t := str(b["target"])
		if t == p.ID || r.find(t) == nil || slices.Contains(e, t) {
			return s.fail("bad_target")
		}
		if p.Shot != nil {
			return s.fail("already_shot")
		}
		p.Shot = &t
		r.advanceNight(now)
	case "result":
		if r.Phase != "result" {
			return s.fail("not_done")
		}
		players := []obj{}
		for _, v := range r.Players {
			players = append(players, obj{"userid": v.ID, "avatar": v.Avatar, "role": v.Role, "choice": v.Choice, "vote_target": v.Vote, "shot_target": v.Shot})
		}
		return ok(obj{"phase": "result", "center": r.Center, "players": players})
	default:
		return s.fail("bad_request")
	}
	return r.nightStatus(p, now)
}
