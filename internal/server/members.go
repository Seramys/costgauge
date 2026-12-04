package server

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

func (s *Server) seatStatus(st *state, teamID string) map[string]any {
	t := st.team(teamID)
	if t == nil {
		return map[string]any{}
	}
	active := st.activeSeats(teamID)
	price := planPrice(t.Plan)
	return map[string]any{
		"seats": t.Seats, "active": active, "available": t.Seats - active,
		"plan": t.Plan, "pricePerSeat": price, "monthly": float64(active) * price,
	}
}

func userView(u User) map[string]any {
	projects := u.Projects
	if projects == nil {
		projects = []string{}
	}
	return map[string]any{
		"id": u.ID, "email": u.Email, "name": u.Name, "teamId": u.TeamID, "role": u.Role, "active": u.Active,
		"projects": projects, "createdAt": u.CreatedAt, "lastSeen": u.LastSeen, "deactivatedAt": u.DeactivatedAt,
	}
}

func validRole(role string) bool {
	switch role {
	case "admin", "finance", "owner", "member":
		return true
	}
	return false
}

// memberCost 统计成员在一段时间里的花费与事件数。
func memberCost(v *teamView, memberID string) (float64, int) {
	cost, n := 0.0, 0
	for _, e := range v.ev {
		if e.MemberID == memberID {
			cost += e.CostUSD
			n++
		}
	}
	return cost, n
}

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		st := s.load()
		from, _ := periodRange("month", s.now())
		v := s.teamView(p.TeamID, from, time.Time{})
		cost := map[string]float64{}
		for _, e := range v.ev {
			cost[e.MemberID] += e.CostUSD
		}
		list := []map[string]any{}
		for _, u := range st.cfg.Users {
			if u.TeamID != p.TeamID {
				continue
			}
			x := userView(u)
			x["costUsd"] = cost[u.ID]
			list = append(list, x)
		}
		sort.Slice(list, func(i, j int) bool {
			a, _ := list[i]["name"].(string)
			b, _ := list[j]["name"].(string)
			return a < b
		})
		writeJSON(w, map[string]any{"users": list, "seats": s.seatStatus(st, p.TeamID)})
	case http.MethodPost:
		s.createUser(w, r, p)
	default:
		fail(w, 405, "method not allowed")
	}
}

// createUser 新建成员。席位满了返回 402。
func (s *Server) createUser(w http.ResponseWriter, r *http.Request, p Principal) User {
	var in struct {
		Email    string   `json:"email"`
		Name     string   `json:"name"`
		Role     string   `json:"role"`
		Projects []string `json:"projects"`
	}
	if !s.decode(w, r, &in, 1<<20) {
		return User{}
	}
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	if in.Email == "" {
		fail(w, 400, "email required")
		return User{}
	}
	if in.Role != "" && !validRole(in.Role) {
		fail(w, 400, "role 只能是 admin / finance / owner / member")
		return User{}
	}
	var created User
	if err := s.update(func(nx *state) error {
		if nx.userByEmail(p.TeamID, in.Email) != nil {
			return errf(409, "成员已存在")
		}
		if t := nx.team(p.TeamID); t != nil && nx.activeSeats(p.TeamID) >= t.Seats {
			return errf(402, "seat limit reached")
		}
		created = User{ID: "u_" + randHex(4), Email: in.Email, Name: cleanText(ifEmptyStr(in.Name, in.Email), 80),
			TeamID: p.TeamID, Role: ifEmptyStr(in.Role, "member"), Projects: in.Projects, Active: true, CreatedAt: time.Now()}
		nx.cfg.Users = append(nx.cfg.Users, created)
		return nil
	}); err != nil {
		s.writeErr(w, err)
		return User{}
	}
	s.audit(r, p, "invite", created.Email, "success")
	return created
}

// writeErr 把写事务里返回的错误按 httpError 的状态码输出。
func (s *Server) writeErr(w http.ResponseWriter, err error) {
	code := 500
	if he, ok := err.(*httpError); ok {
		code = he.code
	}
	fail(w, code, err.Error())
}

func (s *Server) handleUser(w http.ResponseWriter, r *http.Request, p Principal) {
	prefix := "/api/v1/users/"
	if strings.HasPrefix(r.URL.Path, "/api/v1/members/") {
		prefix = "/api/v1/members/"
	}
	id := pathID(r, prefix)
	if strings.HasSuffix(r.URL.Path, "/merge") {
		s.mergeMember(w, r, p)
		return
	}
	st := s.load()
	u := st.user(id)
	if u == nil || u.TeamID != p.TeamID {
		fail(w, 404, "成员不存在")
		return
	}
	switch r.Method {
	case http.MethodGet:
		out := userView(*u)
		from, _ := periodRange("month", s.now())
		cost, n := memberCost(s.teamView(p.TeamID, from, time.Time{}), id)
		out["costUsd"], out["events"] = cost, n
		devs := []map[string]any{}
		for _, d := range st.devices {
			if d.MemberID == id {
				devs = append(devs, map[string]any{"id": d.ID, "name": d.Name, "lastSeen": d.LastSeen, "status": deviceView(st, d).Status})
			}
		}
		out["devices"] = devs
		writeJSON(w, map[string]any{"user": out})
	case http.MethodPatch, http.MethodPut:
		if !p.can("admin") {
			fail(w, 403, "forbidden: 需要 admin 权限")
			return
		}
		var in struct {
			Active   *bool     `json:"active"`
			Role     *string   `json:"role"`
			Name     *string   `json:"name"`
			Projects *[]string `json:"projects"`
		}
		if !s.decode(w, r, &in, 1<<20) {
			return
		}
		if in.Role != nil && !validRole(*in.Role) {
			fail(w, 400, "role 只能是 admin / finance / owner / member")
			return
		}
		err := s.update(func(nx *state) error {
			now := time.Now()
			for i := range nx.cfg.Users {
				u := &nx.cfg.Users[i]
				if u.ID != id || u.TeamID != p.TeamID {
					continue
				}
				if in.Name != nil {
					u.Name = cleanText(*in.Name, 80)
				}
				if in.Projects != nil {
					u.Projects = *in.Projects
				}
				downgraded := false
				if in.Role != nil {
					downgraded = rank[*in.Role] < rank[u.Role]
					u.Role = *in.Role
				}
				if in.Active != nil && *in.Active != u.Active {
					if *in.Active {
						if t := nx.team(p.TeamID); t != nil && nx.activeSeats(p.TeamID) >= t.Seats {
							return errf(402, "seat limit reached")
						}
						u.Active, u.DeactivatedAt = true, time.Time{}
					} else {
						u.Active, u.DeactivatedAt = false, now
					}
				}
				if !u.Active || downgraded {
					// 停用或降权：名下 token 立即作废，得重新签发。
					for _, t := range nx.memberTokens(u.ID) {
						if !u.Active || rank[t.Role] > rank[u.Role] {
							t.RevokedAt = now
							if err := s.docs.Put(docToken, t.ID, t); err != nil {
								return err
							}
						}
					}
				}
			}
			return nil
		})
		if err != nil {
			s.writeErr(w, err)
			return
		}
		s.audit(r, p, "member-update", id, "success")
		writeJSON(w, map[string]any{"ok": true})
	case http.MethodDelete:
		if !p.can("admin") {
			fail(w, 403, "forbidden: 需要 admin 权限")
			return
		}
		// 默认软删除：保留成员记录与事件归属。账本里有他名下的事件时不允许硬删。
		purge := r.URL.Query().Get("purge") == "1"
		if purge {
			if _, n := memberCost(s.teamView(p.TeamID, time.Time{}, time.Time{}), id); n > 0 {
				fail(w, 409, "该成员名下有账本事件，不能硬删除；请改为停用，或用 members/merge 并入他人")
				return
			}
		}
		err := s.update(func(nx *state) error {
			now := time.Now()
			kept := nx.cfg.Users[:0]
			for _, u := range nx.cfg.Users {
				if u.ID == id && u.TeamID == p.TeamID {
					if purge {
						continue
					}
					u.Active, u.DeactivatedAt = false, now
				}
				kept = append(kept, u)
			}
			nx.cfg.Users = kept
			for _, t := range nx.memberTokens(id) {
				t.RevokedAt = now
				if err := s.docs.Put(docToken, t.ID, t); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			s.writeErr(w, err)
			return
		}
		s.audit(r, p, "member-deactivate", id, "success")
		writeJSON(w, map[string]any{"ok": true, "purged": purge})
	default:
		fail(w, 405, "method not allowed")
	}
}

// mergeMember 把 from 的设备、归属区间、事件全部并给 to，from 随即停用。
// 用于同一个人换了邮箱 / 重复入队。
func (s *Server) mergeMember(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	if !p.can("admin") {
		fail(w, 403, "forbidden: 需要 admin 权限")
		return
	}
	var in struct{ From, To string }
	if !s.decode(w, r, &in, 1<<20) {
		return
	}
	err := s.update(func(nx *state) error {
		from, to := nx.user(in.From), nx.user(in.To)
		if from == nil || to == nil || from.TeamID != p.TeamID || to.TeamID != p.TeamID || from.ID == to.ID {
			return errf(404, "成员不存在")
		}
		for devID, list := range nx.bindings {
			changed := false
			for j := range list {
				if list[j].MemberID == from.ID {
					list[j].MemberID = to.ID
					if err := s.docs.Put(docBinding, bindingKey(list[j]), list[j]); err != nil {
						return err
					}
					changed = true
				}
			}
			if changed {
				nx.bindings[devID] = list
			}
		}
		for _, t := range nx.memberTokens(from.ID) {
			t.MemberID = to.ID
			if err := s.docs.Put(docToken, t.ID, t); err != nil {
				return err
			}
		}
		for id, d := range nx.devices {
			if d.MemberID == from.ID {
				d.MemberID, d.Member = to.ID, to.Name
				nx.devices[id] = d
				if err := s.docs.Put(docDevice, id, d); err != nil {
					return err
				}
			}
		}
		for i := range nx.cfg.Users {
			if nx.cfg.Users[i].ID == from.ID {
				nx.cfg.Users[i].Active = false
				nx.cfg.Users[i].DeactivatedAt = time.Now()
			}
		}
		return nil
	})
	if err != nil {
		s.writeErr(w, err)
		return
	}
	n := s.rewrite(func(e *model.Event) bool {
		if e.MemberID == in.From {
			e.MemberID = in.To
			return true
		}
		return false
	})
	s.audit(r, p, "member-merge", in.From+" → "+in.To, "success")
	writeJSON(w, map[string]any{"ok": true, "events": n})
}

func (s *Server) handleTeams(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		st := s.load()
		writeJSON(w, map[string]any{"team": st.team(p.TeamID), "seats": s.seatStatus(st, p.TeamID), "sso": st.cfg.SSO.Enabled})
	case http.MethodPost:
		if !p.can("admin") {
			fail(w, 403, "forbidden: 需要 admin 权限")
			return
		}
		var in struct {
			Name  string `json:"name"`
			Plan  string `json:"plan"`
			Seats int    `json:"seats"`
		}
		if !s.decode(w, r, &in, 1<<20) {
			return
		}
		if strings.TrimSpace(in.Name) == "" {
			fail(w, 400, "name required")
			return
		}
		t := Team{ID: "t_" + randHex(4), Name: cleanText(in.Name, 80), Plan: ifEmptyStr(in.Plan, "team"), Seats: in.Seats, CreatedAt: time.Now()}
		if t.Seats <= 0 {
			t.Seats = 20
		}
		err := s.update(func(nx *state) error {
			nx.cfg.Teams = append(nx.cfg.Teams, t)
			return seedTeamDefaults(nx, t, s.docs)
		})
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "team-create", t.ID, "success")
		writeJSON(w, map[string]any{"team": t})
	case http.MethodPut, http.MethodPatch:
		// 只有团队管理员能改本团队的设置
		if !p.can("admin") {
			fail(w, 403, "forbidden: 需要 admin 权限")
			return
		}
		var in struct {
			Name  *string `json:"name"`
			Plan  *string `json:"plan"`
			Seats *int    `json:"seats"`
		}
		if !s.decode(w, r, &in, 1<<20) {
			return
		}
		if in.Plan != nil && *in.Plan != "starter" && *in.Plan != "team" && *in.Plan != "business" {
			fail(w, 400, "plan 只能是 starter / team / business")
			return
		}
		if in.Seats != nil && *in.Seats <= 0 {
			fail(w, 400, "seats 必须大于 0")
			return
		}
		st := s.load()
		if in.Seats != nil && *in.Seats < st.activeSeats(p.TeamID) {
			fail(w, 409, "席位不能少于在册成员数")
			return
		}
		err := s.update(func(nx *state) error {
			for i := range nx.cfg.Teams {
				t := &nx.cfg.Teams[i]
				if t.ID != p.TeamID {
					continue
				}
				if in.Name != nil {
					t.Name = cleanText(*in.Name, 80)
				}
				if in.Plan != nil {
					t.Plan = *in.Plan
				}
				if in.Seats != nil {
					t.Seats = *in.Seats
				}
			}
			return nil
		})
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "team-update", p.TeamID, "success")
		writeJSON(w, map[string]any{"team": s.load().team(p.TeamID)})
	default:
		fail(w, 405, "method not allowed")
	}
}

// ---------------- SCIM 2.0 ----------------

func scimUser(u User) map[string]any {
	return map[string]any{
		"schemas":  []string{"urn:ietf:params:scim:schemas:core:2.0:User"},
		"id":       u.ID,
		"userName": u.Email,
		"name":     map[string]any{"formatted": u.Name},
		"emails":   []any{map[string]any{"value": u.Email, "primary": true}},
		"active":   u.Active,
		"roles":    []any{map[string]any{"value": u.Role, "primary": true}},
		"meta":     map[string]any{"resourceType": "User", "created": u.CreatedAt, "lastModified": u.CreatedAt},
	}
}

// handleSCIMUsers 列出 / 创建成员。目录同步用的 token 必须是管理员 token（路由层已校验）。
func (s *Server) handleSCIMUsers(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		st := s.load()
		list := []any{}
		for _, u := range st.cfg.Users {
			if u.TeamID == p.TeamID {
				list = append(list, scimUser(u))
			}
		}
		writeJSON(w, map[string]any{
			"schemas":      []string{"urn:ietf:params:scim:api:messages:2.0:ListResponse"},
			"totalResults": len(list), "startIndex": 1, "itemsPerPage": len(list), "Resources": list,
		})
	case http.MethodPost:
		var in struct {
			UserName string `json:"userName"`
			Name     struct {
				Formatted string `json:"formatted"`
				GivenName string `json:"givenName"`
			} `json:"name"`
			Emails []struct {
				Value string `json:"value"`
			} `json:"emails"`
			Active *bool `json:"active"`
			Roles  []struct {
				Value string `json:"value"`
			} `json:"roles"`
		}
		body, ok := readBody(w, r, 1<<20)
		if !ok {
			return
		}
		if err := json.Unmarshal(body, &in); err != nil {
			fail(w, 400, err.Error())
			return
		}
		email := strings.ToLower(strings.TrimSpace(in.UserName))
		if email == "" && len(in.Emails) > 0 {
			email = strings.ToLower(strings.TrimSpace(in.Emails[0].Value))
		}
		if email == "" {
			fail(w, 400, "userName required")
			return
		}
		role := ""
		if len(in.Roles) > 0 {
			role = in.Roles[0].Value
		}
		name := in.Name.Formatted
		if name == "" {
			name = in.Name.GivenName
		}
		active := true
		if in.Active != nil {
			active = *in.Active
		}
		var created User
		err := s.update(func(nx *state) error {
			if u := nx.userByEmail(p.TeamID, email); u != nil {
				created = *u
				return nil
			}
			if t := nx.team(p.TeamID); t != nil && nx.activeSeats(p.TeamID) >= t.Seats {
				return errf(402, "seat limit reached")
			}
			if role != "" && !validRole(role) {
				return errf(400, "role 只能是 admin / finance / owner / member")
			}
			created = User{ID: "u_" + randHex(4), Email: email, Name: cleanText(ifEmptyStr(name, email), 80),
				TeamID: p.TeamID, Role: ifEmptyStr(role, "member"), Active: active, CreatedAt: time.Now()}
			if !active {
				created.DeactivatedAt = time.Now()
			}
			nx.cfg.Users = append(nx.cfg.Users, created)
			return nil
		})
		if err != nil {
			s.writeErr(w, err)
			return
		}
		s.audit(r, p, "scim-create", email, "success")
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, scimUser(created))
	default:
		fail(w, 405, "method not allowed")
	}
}

func (s *Server) handleSCIMUser(w http.ResponseWriter, r *http.Request, p Principal) {
	id := pathID(r, "/api/v1/scim/v2/Users/")
	st := s.load()
	u := st.user(id)
	if u == nil || u.TeamID != p.TeamID {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, scimUser(*u))
	case http.MethodPatch, http.MethodPut:
		var in struct {
			Active *bool `json:"active"`
			Roles  []struct {
				Value string `json:"value"`
			} `json:"roles"`
			Operations []struct {
				Op    string `json:"op"`
				Path  string `json:"path"`
				Value any    `json:"value"`
			} `json:"Operations"`
		}
		body, ok := readBody(w, r, 1<<20)
		if !ok {
			return
		}
		if err := json.Unmarshal(body, &in); err != nil {
			fail(w, 400, err.Error())
			return
		}
		active := in.Active
		role := ""
		if len(in.Roles) > 0 {
			role = in.Roles[0].Value
		}
		for _, op := range in.Operations {
			if !strings.EqualFold(strings.TrimSpace(op.Path), "active") {
				continue
			}
			switch v := op.Value.(type) {
			case bool:
				active = &v
			case map[string]any:
				if b, ok := v["value"].(bool); ok {
					active = &b
				}
			}
		}
		if role != "" && !validRole(role) {
			fail(w, 400, "role 只能是 admin / finance / owner / member")
			return
		}
		err := s.update(func(nx *state) error {
			for i := range nx.cfg.Users {
				u := &nx.cfg.Users[i]
				if u.ID != id || u.TeamID != p.TeamID {
					continue
				}
				now := time.Now()
				if role != "" && role != u.Role {
					u.Role = role
					for _, t := range nx.memberTokens(u.ID) {
						if rank[t.Role] > rank[role] {
							t.RevokedAt = now
							if err := s.docs.Put(docToken, t.ID, t); err != nil {
								return err
							}
						}
					}
				}
				if active != nil && *active != u.Active {
					u.Active = *active
					if *active {
						u.DeactivatedAt = time.Time{}
					} else {
						u.DeactivatedAt = now
						for _, t := range nx.memberTokens(u.ID) {
							t.RevokedAt = now
							if err := s.docs.Put(docToken, t.ID, t); err != nil {
								return err
							}
						}
					}
				}
			}
			return nil
		})
		if err != nil {
			s.writeErr(w, err)
			return
		}
		s.audit(r, p, "scim-update", id, "success")
		writeJSON(w, scimUser(*s.load().user(id)))
	// SCIM 的 DELETE 是「停止供给」：停用并吊销 token，成员记录与事件归属都保留。
	case http.MethodDelete:
		err := s.update(func(nx *state) error {
			now := time.Now()
			for i := range nx.cfg.Users {
				u := &nx.cfg.Users[i]
				if u.ID == id && u.TeamID == p.TeamID {
					u.Active, u.DeactivatedAt = false, now
					for _, t := range nx.memberTokens(u.ID) {
						t.RevokedAt = now
						if err := s.docs.Put(docToken, t.ID, t); err != nil {
							return err
						}
					}
				}
			}
			return nil
		})
		if err != nil {
			s.writeErr(w, err)
			return
		}
		s.audit(r, p, "scim-deactivate", id, "success")
		w.WriteHeader(http.StatusNoContent)
	default:
		fail(w, 405, "method not allowed")
	}
}
