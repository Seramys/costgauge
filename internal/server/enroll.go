package server

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/meter-dev/meter/internal/model"
)

// EnrollCode 是入队码：管理员签发，成员用它把设备登记到自己名下。
// 与 token 一样只存 sha256 哈希。
type EnrollCode struct {
	Code      string    `json:"code"` // sha256(明文)
	TeamID    string    `json:"teamId"`
	MemberID  string    `json:"memberId,omitempty"` // 指定给某位成员（需先在成员表里）
	Role      string    `json:"role,omitempty"`     // 首次入队自动建成员时用的角色
	MaxUses   int       `json:"maxUses"`            // 0 = 不限次数
	Uses      int       `json:"uses"`
	ExpiresAt time.Time `json:"expiresAt"`
	CreatedBy string    `json:"createdBy,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	Note      string    `json:"note,omitempty"`
}

func (c EnrollCode) usable(now time.Time) bool {
	if !c.ExpiresAt.IsZero() && now.After(c.ExpiresAt) {
		return false
	}
	return c.MaxUses <= 0 || c.Uses < c.MaxUses
}

// Binding 是「设备 → 成员」的一段生效区间。设备转手时关掉旧区间、开一段新的，
// 历史事件按发生时间落在哪段区间归给谁，而不是跟着设备当前的主人走。
type Binding struct {
	DeviceID string    `json:"deviceId"`
	TeamID   string    `json:"teamId"`
	MemberID string    `json:"memberId"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to,omitempty"`     // 零值 = 当前生效
	Source   string    `json:"source,omitempty"` // enroll | admin
}

var deviceIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{2,63}$`)

func validDeviceID(id string) bool { return deviceIDRe.MatchString(id) }

func newEnrollCode() string { return "mtc_" + randHex(10) }

// cleanText 去掉控制字符并截断，防止把超长字符串或终端转义序列写进账本。
// 截断按 rune 边界切，不会留下半个 UTF-8 字符。
func cleanText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 && r != '	' || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if utf8.RuneCountInString(s) <= max {
		return strings.TrimSpace(s)
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:max-1])) + "…"
}

func (s *Server) handleEnrollCodes(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		st := s.load()
		out := []map[string]any{}
		for _, c := range st.enrolls {
			if c.TeamID != p.TeamID {
				continue
			}
			out = append(out, map[string]any{
				"id": c.Code[:16], "memberId": c.MemberID, "member": st.memberName(c.MemberID), "maxUses": c.MaxUses, "uses": c.Uses,
				"expiresAt": c.ExpiresAt, "createdAt": c.CreatedAt, "note": c.Note, "usable": c.usable(time.Now()),
			})
		}
		sort.Slice(out, func(i, j int) bool {
			a, _ := out[i]["createdAt"].(time.Time)
			b, _ := out[j]["createdAt"].(time.Time)
			return a.After(b)
		})
		writeJSON(w, map[string]any{"codes": out})
	case http.MethodPost:
		var in struct {
			MemberID string `json:"memberId"`
			Email    string `json:"email"`
			MaxUses  int    `json:"maxUses"`
			TTLHours int    `json:"ttlHours"`
			Role     string `json:"role"`
			Note     string `json:"note"`
		}
		if !s.decode(w, r, &in, 1<<20) {
			return
		}
		st := s.load()
		memberID := in.MemberID
		if memberID == "" && in.Email != "" {
			if u := st.userByEmail(p.TeamID, in.Email); u != nil {
				memberID = u.ID
			}
		}
		if memberID != "" && st.user(memberID) == nil {
			fail(w, 404, "成员不存在")
			return
		}
		role := strings.ToLower(strings.TrimSpace(in.Role))
		if role != "" && role != "member" && role != "owner" && role != "finance" {
			fail(w, 400, "role 只能是 member / owner / finance")
			return
		}
		ttl := in.TTLHours
		if ttl <= 0 {
			ttl = 7 * 24
		}
		plain := newEnrollCode()
		c := EnrollCode{Code: hashToken(plain), TeamID: p.TeamID, MemberID: memberID, Role: role, MaxUses: in.MaxUses,
			ExpiresAt: time.Now().Add(time.Duration(ttl) * time.Hour), CreatedBy: p.TokenID, CreatedAt: time.Now(), Note: cleanText(in.Note, 200)}
		if err := s.update(func(nx *state) error {
			nx.enrolls[c.Code] = c
			return s.docs.Put(docEnroll, c.Code, c)
		}); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "enroll-code", memberID, "success")
		writeJSON(w, map[string]any{"code": plain, "expiresAt": c.ExpiresAt, "maxUses": c.MaxUses, "memberId": memberID})
	default:
		fail(w, 405, "method not allowed")
	}
}

func (s *Server) handleEnrollCode(w http.ResponseWriter, r *http.Request, p Principal) {
	id := pathID(r, "/api/v1/enroll-codes/")
	if r.Method != http.MethodDelete {
		fail(w, 405, "method not allowed")
		return
	}
	if err := s.update(func(nx *state) error {
		for k, c := range nx.enrolls {
			if c.TeamID == p.TeamID && strings.HasPrefix(k, id) {
				delete(nx.enrolls, k)
				return s.docs.Delete(docEnroll, k)
			}
		}
		return nil
	}); err != nil {
		fail(w, 500, err.Error())
		return
	}
	s.audit(r, p, "enroll-code-revoke", id, "success")
	writeJSON(w, map[string]any{"ok": true})
}

type enrollReq struct {
	Code       string `json:"code"`
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Email      string `json:"email"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	OS         string `json:"os"`
}

// handleEnroll 是成员接入的入口：入队码 → 成员身份 → 设备归属 → 设备 token。
// 明文 token 只在这一次响应里出现。
func (s *Server) handleEnroll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	var in enrollReq
	if !s.decode(w, r, &in, 1<<20) {
		return
	}
	in.Code = strings.TrimSpace(in.Code)
	if in.Code == "" || !validDeviceID(in.DeviceID) {
		fail(w, 400, "需要 code 与合法的 deviceId（4–64 位字母、数字、. _ : -）")
		return
	}
	// 先把明文换掉，后面只传哈希。
	codeHash := hashToken(in.Code)
	in.Code = ""
	st := s.load()
	code, ok := st.enrolls[codeHash]
	if !ok || !code.usable(time.Now()) {
		s.auditAnon(r, code.TeamID, "enroll", in.DeviceID, "denied: 无效或过期的入队码")
		fail(w, 401, "入队码无效、已用完或已过期")
		return
	}
	var herr *httpError
	resp, err := s.enroll(r, codeHash, code, &in)
	if err != nil {
		if herr == nil {
			herr = errf(500, err.Error())
		}
		s.auditAnon(r, code.TeamID, "enroll", in.DeviceID, "denied: "+herr.Error())
		fail(w, herr.code, herr.Error())
		return
	}
	s.auditAnon(r, code.TeamID, "enroll", in.DeviceID+" → "+fmt.Sprint(resp["memberId"]), "success")
	writeJSON(w, resp)
}

func (s *Server) enroll(r *http.Request, codeHash string, code EnrollCode, in *enrollReq) (map[string]any, error) {
	now := time.Now()
	secret := newSecret()
	var resp map[string]any
	var herr *httpError
	err := s.update(func(nx *state) error {
		team := nx.team(code.TeamID)
		if team == nil {
			herr = errf(410, "入队码所属团队已不存在")
			return herr
		}
		var member *User
		if code.MemberID != "" {
			member = nx.user(code.MemberID)
		}
		if member == nil && strings.TrimSpace(in.Email) != "" {
			member = nx.userByEmail(team.ID, in.Email)
		}
		if member != nil && !member.Active {
			herr = errf(403, "成员已停用")
			return herr
		}
		if member == nil {
			if strings.TrimSpace(in.Email) == "" && strings.TrimSpace(in.Name) == "" {
				herr = errf(400, "入队需要 email 或 name")
				return herr
			}
			if nx.activeSeats(team.ID) >= team.Seats {
				herr = errf(402, "seat limit reached")
				return herr
			}
			email := strings.ToLower(strings.TrimSpace(in.Email))
			name := cleanText(ifEmptyStr(in.Name, ifEmptyStr(email, "成员")), 80)
			nx.cfg.Users = append(nx.cfg.Users, User{
				ID: "u_" + randHex(4), Email: email, Name: name, TeamID: team.ID,
				Role: ifEmptyStr(code.Role, "member"), Active: true, CreatedAt: now,
			})
			member = &nx.cfg.Users[len(nx.cfg.Users)-1]
		}

		dev := nx.devices[in.DeviceID]
		prevMember := dev.MemberID
		dev.ID, dev.Name = in.DeviceID, cleanText(ifEmptyStr(in.DeviceName, in.DeviceID), 120)
		dev.TeamID, dev.Team, dev.MemberID, dev.Member = team.ID, team.Name, member.ID, member.Name
		dev.Version, dev.OS = cleanText(in.Version, 40), cleanText(in.OS, 60)
		if dev.FirstSeen.IsZero() {
			dev.FirstSeen = now
		}
		dev.LastSeen, dev.Status = now, "active"

		// 这台设备上旧的入队 token 全部作废：换了主人之后，旧 token 不能继续上报。
		for _, t := range nx.deviceTokens(dev.ID) {
			if t.Kind == "enroll" && t.RevokedAt.IsZero() {
				t.RevokedAt = now
				if err := s.docs.Put(docToken, t.ID, t); err != nil {
					return err
				}
			}
		}
		// 归属区间：同一人重复入队沿用当前区间；换人则关旧开新。
		openNew := true
		list := nx.bindings[dev.ID]
		for i := range list {
			if !list[i].To.IsZero() {
				continue
			}
			if list[i].MemberID == member.ID && list[i].TeamID == team.ID {
				openNew = false
				continue
			}
			list[i].To = now
			if err := s.docs.Put(docBinding, bindingKey(list[i]), list[i]); err != nil {
				return err
			}
		}
		nx.bindings[dev.ID] = list
		if openNew {
			b := Binding{DeviceID: dev.ID, TeamID: team.ID, MemberID: member.ID, From: now, Source: "enroll"}
			if err := s.docs.Put(docBinding, bindingKey(b), b); err != nil {
				return err
			}
			nx.bindings[dev.ID] = append(append([]Binding(nil), list...), b)
		}

		tok := &Token{Secret: hashToken(secret), TeamID: team.ID, MemberID: member.ID, DeviceID: dev.ID, Role: member.Role,
			Kind: "enroll", Label: dev.Name, CreatedBy: code.CreatedBy, CreatedAt: now, ExpiresAt: now.AddDate(0, 0, 90)}
		tok.Scopes = append(roleScopes(member.Role), "ingest", "guard")
		if err := nx.issueToken(tok, s.docs); err != nil {
			return err
		}
		if err := s.docs.Put(docDevice, dev.ID, dev); err != nil {
			return err
		}
		nx.devices[dev.ID] = dev

		if c, ok := nx.enrolls[codeHash]; ok && c.TeamID == team.ID {
			c.Uses++
			nx.enrolls[codeHash] = c
			if err := s.docs.Put(docEnroll, codeHash, c); err != nil {
				return err
			}
		}
		resp = map[string]any{
			"token": secret, "tokenId": tok.ID, "deviceId": dev.ID, "deviceName": dev.Name,
			"teamId": team.ID, "teamName": team.Name, "memberId": member.ID, "memberName": member.Name,
			"role": member.Role, "expiresAt": tok.ExpiresAt, "serverVersion": Version,
		}
		if herr == nil && prevMember != "" && prevMember != member.ID {
			resp["previousMemberId"] = prevMember
		}
		return nil
	})
	if err != nil {
		if herr != nil {
			return nil, herr
		}
		return nil, err
	}
	// 这台设备此前没人认领的事件，归到第一位登记的人名下。
	s.attributeUnstamped(in.DeviceID, resp["memberId"].(string), resp["teamId"].(string))
	return resp, nil
}

func bindingKey(b Binding) string {
	return b.DeviceID + "|" + b.From.UTC().Format("20060102T150405.000000000Z")
}

// attributeUnstamped 把设备上「还没有成员」的事件补上归属。只动 MemberID 为空的行，
// 已经由别的归属区间认领的历史不会被改写。
func (s *Server) attributeUnstamped(deviceID, memberID, teamID string) int {
	return s.rewrite(func(e *model.Event) bool {
		if e.DeviceID == deviceID && e.MemberID == "" {
			e.MemberID = memberID
			if e.TeamID == "" {
				e.TeamID = teamID
			}
			return true
		}
		return false
	})
}

// ---------------- 设备 ----------------

func deviceView(st *state, d Device) Device {
	if d.Member == "" {
		d.Member = st.memberName(d.MemberID)
	}
	if t := st.team(d.TeamID); t != nil {
		d.Team = t.Name
	}
	now := time.Now()
	valid := false
	for _, t := range st.deviceTokens(d.ID) {
		if t.RevokedAt.IsZero() && (t.ExpiresAt.IsZero() || now.Before(t.ExpiresAt)) {
			valid = true
		}
	}
	switch {
	case !d.LastSeen.IsZero() && now.Sub(d.LastSeen) > 72*time.Hour:
		d.Status = "stale"
	case !valid && d.LastSeen.After(time.Now().Add(-72*time.Hour)):
		// 还在上报的设备一定有有效 token（可能是旧式共享 token，不在设备名下），这里不判 revoked
		d.Status = "active"
	case !valid && !d.FirstSeen.IsZero():
		d.Status = "revoked"
	case d.Status == "":
		d.Status = "active"
	}
	return d
}

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	st := s.load()
	q := r.URL.Query()
	member, status := q.Get("member"), q.Get("status")
	list := []Device{}
	for _, d := range st.devices {
		if d.TeamID != p.TeamID {
			continue
		}
		if member != "" && d.MemberID != member {
			continue
		}
		d = deviceView(st, d)
		if status != "" && d.Status != status {
			continue
		}
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].LastSeen.After(list[j].LastSeen) })
	writeJSON(w, map[string]any{"devices": list})
}

func (s *Server) handleDevice(w http.ResponseWriter, r *http.Request, p Principal) {
	id := pathID(r, "/api/v1/devices/")
	st := s.load()
	dev, ok := st.devices[id]
	if !ok || dev.TeamID != p.TeamID {
		fail(w, 404, "设备不存在")
		return
	}
	switch r.Method {
	case http.MethodGet:
		out := map[string]any{"device": deviceView(st, dev), "bindings": st.bindings[id]}
		v := s.teamView(p.TeamID, time.Time{}, time.Time{})
		var cost float64
		var events int
		for _, e := range v.ev {
			if e.DeviceID == id {
				cost += e.CostUSD
				events++
			}
		}
		out["costUsd"], out["events"] = cost, events
		writeJSON(w, out)
	case http.MethodPost: // 绑定 / 改绑成员
		var in struct {
			MemberID string `json:"memberId"`
			Email    string `json:"email"`
		}
		if !s.decode(w, r, &in, 1<<20) {
			return
		}
		if !p.can("admin") {
			fail(w, 403, "forbidden: 需要 admin 权限")
			return
		}
		member := st.user(in.MemberID)
		if member == nil && in.Email != "" {
			member = st.userByEmail(p.TeamID, in.Email)
		}
		if member == nil || member.TeamID != p.TeamID {
			fail(w, 404, "成员不存在")
			return
		}
		if !member.Active {
			fail(w, 403, "成员已停用")
			return
		}
		if err := s.update(func(nx *state) error {
			now := time.Now()
			list := nx.bindings[id]
			for i := range list {
				if list[i].To.IsZero() {
					list[i].To = now
					if err := s.docs.Put(docBinding, bindingKey(list[i]), list[i]); err != nil {
						return err
					}
				}
			}
			b := Binding{DeviceID: id, TeamID: member.TeamID, MemberID: member.ID, From: now, Source: "admin"}
			if err := s.docs.Put(docBinding, bindingKey(b), b); err != nil {
				return err
			}
			nx.bindings[id] = append(append([]Binding(nil), list...), b)
			d := nx.devices[id]
			d.TeamID, d.MemberID, d.Member = member.TeamID, member.ID, member.Name
			if t := nx.team(member.TeamID); t != nil {
				d.Team = t.Name
			}
			nx.devices[id] = d
			if err := s.docs.Put(docDevice, id, d); err != nil {
				return err
			}
			for _, t := range nx.deviceTokens(id) {
				if t.Kind == "enroll" && t.RevokedAt.IsZero() && t.MemberID != member.ID {
					t.MemberID, t.TeamID = member.ID, member.TeamID
					if err := s.docs.Put(docToken, t.ID, t); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.attributeUnstamped(id, member.ID, member.TeamID)
		s.audit(r, p, "device-bind", id+" → "+member.ID, "success")
		writeJSON(w, map[string]any{"ok": true, "memberId": member.ID})
	case http.MethodDelete:
		if !p.can("admin") {
			fail(w, 403, "forbidden: 需要 admin 权限")
			return
		}
		if err := s.update(func(nx *state) error {
			now := time.Now()
			list := nx.bindings[id]
			for i := range list {
				if list[i].To.IsZero() {
					list[i].To = now
					if err := s.docs.Put(docBinding, bindingKey(list[i]), list[i]); err != nil {
						return err
					}
				}
			}
			delete(nx.bindings, id)
			delete(nx.devices, id)
			if err := s.docs.Delete(docDevice, id); err != nil {
				return err
			}
			for _, t := range nx.deviceTokens(id) {
				t.RevokedAt = now
				if err := s.docs.Put(docToken, t.ID, t); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "device-remove", id, "success")
		writeJSON(w, map[string]any{"ok": true})
	default:
		fail(w, 405, "method not allowed")
	}
}
