package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Token 是一枚接入凭证。Secret 存的是 sha256 后的哈希，明文只在签发时返回一次。
//
// 作用域（Scopes）决定能做什么：
//
//	ingest          上报事件 / findings / yield / 回执
//	guard           拉取 guard pack、策略签名
//	read:self       只看自己的数据
//	read:team       团队汇总（成员 / 项目 / 模型维度）
//	read:sessions   会话明细
//	read:finance    账单 / 关账 / 对账
//	write:finance   关账、录账单
//	manage:project  自己名下项目的预算
//	admin           全部，含成员 / token / 策略 / 告警通道
type Token struct {
	ID        string    `json:"id"`
	Secret    string    `json:"secret"` // sha256(明文)
	TeamID    string    `json:"teamId"`
	MemberID  string    `json:"memberId,omitempty"`
	DeviceID  string    `json:"deviceId,omitempty"` // 入队 token 绑定的设备：只能以这台设备的身份上报
	Role      string    `json:"role"`               // admin | finance | owner | member
	Scopes    []string  `json:"scopes"`
	Kind      string    `json:"kind"` // bootstrap | api | enroll | sso | legacy
	Label     string    `json:"label,omitempty"`
	CreatedBy string    `json:"createdBy,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt,omitempty"` // 零值 = 不过期
	RevokedAt time.Time `json:"revokedAt,omitempty"`
	LastSeen  time.Time `json:"lastSeen,omitempty"`
}

// view 是对外输出：哈希永不离开服务端。
func (t *Token) view() map[string]any {
	return map[string]any{
		"id": t.ID, "teamId": t.TeamID, "memberId": t.MemberID, "deviceId": t.DeviceID,
		"role": t.Role, "scopes": t.Scopes, "kind": t.Kind, "label": t.Label,
		"createdAt": t.CreatedAt, "expiresAt": t.ExpiresAt, "revokedAt": t.RevokedAt, "lastSeen": t.LastSeen,
		"active": t.RevokedAt.IsZero() && (t.ExpiresAt.IsZero() || time.Now().Before(t.ExpiresAt)),
	}
}

// roleScopes 返回一个角色默认具备的作用域。
func roleScopes(role string) []string {
	switch role {
	case "admin":
		return []string{"admin", "ingest", "guard", "read:self", "read:team", "read:sessions", "read:finance", "write:finance", "manage:project"}
	case "finance":
		return []string{"read:self", "read:team", "read:finance", "write:finance"}
	case "owner":
		return []string{"read:self", "read:team", "read:sessions", "manage:project"}
	}
	return []string{"read:self", "read:sessions"}
}

// normScopes 给旧 token（没有作用域）按角色补齐，并保证设备类 token 能上报。
func normScopes(t *Token) []string {
	sc := append([]string(nil), t.Scopes...)
	if len(sc) == 0 {
		sc = roleScopes(t.Role)
	}
	has := map[string]bool{}
	for _, x := range sc {
		has[x] = true
	}
	if t.Kind == "enroll" || t.Kind == "legacy" {
		for _, need := range []string{"ingest", "guard"} {
			if !has[need] {
				sc = append(sc, need)
			}
		}
	}
	return sc
}

// rank 给角色排序，用来判断一次调岗是升权还是降权。
var rank = map[string]int{"admin": 3, "owner": 2, "finance": 2, "member": 1}

// Principal 是一次请求的调用身份。
type Principal struct {
	TokenID  string
	TeamID   string
	MemberID string
	DeviceID string
	Role     string
	Projects []string
	Scopes   map[string]bool
	Kind     string
	Email    string
	Name     string
}

func (p Principal) can(perm string) bool {
	if p.Role == "admin" {
		return true
	}
	return p.Scopes[perm]
}

// teamWide 判断是否看得到整个团队。member 且能定位到人的，只看自己的行；
// 没有成员身份的 token（旧式共享 token）沿用旧行为，看整个团队。
func (p Principal) teamWide() bool {
	return p.can("read:team") || p.MemberID == ""
}

// ownsProject 判断 owner 是否管这个项目；没配项目范围的 owner 管全部。
func (p Principal) ownsProject(project string) bool {
	if p.Role == "admin" || len(p.Projects) == 0 {
		return true
	}
	for _, x := range p.Projects {
		if strings.EqualFold(x, project) {
			return true
		}
	}
	return false
}

func hashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func newSecret() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return "mtr_" + hex.EncodeToString(b)
}

// identity 解析 Bearer token。过期、已吊销、或所属成员已停用的 token 一律拒绝。
func (s *Server) identity(r *http.Request) (Principal, bool) {
	tok := bearer(r)
	if tok == "" || len(tok) > 256 {
		return Principal{}, false
	}
	st := s.load()
	t := st.tokens[hashToken(tok)]
	if t == nil {
		return Principal{}, false
	}
	now := time.Now()
	if !t.RevokedAt.IsZero() || (!t.ExpiresAt.IsZero() && now.After(t.ExpiresAt)) {
		return Principal{}, false
	}
	var u *User
	if t.MemberID != "" {
		u = st.user(t.MemberID)
		if u == nil || !u.Active || u.TeamID != t.TeamID {
			return Principal{}, false
		}
	}
	sc := map[string]bool{}
	// 有效角色取 token 与成员记录里较低的那个：调岗、降权立即生效，
	// 而升权必须换发新 token——旧的低权限 token 不会跟着成员一起变强。
	role := t.Role
	if u != nil && rank[u.Role] <= rank[role] {
		role = u.Role
	}
	allowed := roleScopes(role)
	if t.Kind == "enroll" || t.Kind == "legacy" {
		allowed = append(allowed, "ingest", "guard")
	}
	for _, x := range t.Scopes {
		if containsStr(allowed, x) {
			sc[x] = true
		}
	}
	p := Principal{
		TokenID: t.ID, TeamID: t.TeamID, MemberID: t.MemberID, DeviceID: t.DeviceID, Role: role,
		Scopes: sc, Kind: t.Kind,
	}
	if u := st.user(t.MemberID); u != nil {
		p.Projects, p.Email, p.Name = u.Projects, u.Email, u.Name
	}
	s.seen.touchToken(t.ID, now)
	return p, true
}

type handlerFunc func(w http.ResponseWriter, r *http.Request, p Principal)

// route 是受保护接口的统一入口：安全头、CORS、认证、鉴权、限流。
func (s *Server) route(perm string, h handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.secureHeaders(w, r)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		p, ok := s.identity(r)
		if !ok {
			fail(w, 401, "unauthorized")
			return
		}
		if !p.can(perm) {
			fail(w, 403, "forbidden: 需要 "+perm+" 权限")
			return
		}
		if !s.limiter.allow("tok:"+p.TokenID, 600) {
			w.Header().Set("Retry-After", "1")
			fail(w, 429, "rate limited")
			return
		}
		h(w, r, p)
	})
}

// anon 是匿名接口（入队、SSO）的入口：按 IP 限流。
func (s *Server) anon(h http.HandlerFunc, perMinute float64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.secureHeaders(w, r)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !s.limiter.allow("ip:"+clientIP(r), perMinute) {
			w.Header().Set("Retry-After", "10")
			fail(w, 429, "rate limited")
			return
		}
		h(w, r)
	})
}

func (s *Server) secureHeaders(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	if origin := r.Header.Get("Origin"); origin != "" && s.opts.corsOK(origin) {
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Vary", "Origin")
		h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Content-Encoding")
		h.Set("Access-Control-Max-Age", "600")
	}
}

// ---------------- 限流 ----------------

type bucket struct {
	n  float64
	at time.Time
}

type rateLimiter struct {
	mu sync.Mutex
	m  map[string]*bucket
}

func newRateLimiter() *rateLimiter { return &rateLimiter{m: map[string]*bucket{}} }

// allow 是按 key 的令牌桶：每分钟补 perMinute 个名额，桶容量即一分钟的量。
func (l *rateLimiter) allow(key string, perMinute float64) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.m[key]
	if b == nil {
		if len(l.m) > 100000 {
			l.sweepLocked(now)
		}
		b = &bucket{n: perMinute, at: now}
		l.m[key] = b
	}
	if refill := now.Sub(b.at).Minutes() * perMinute; refill > 0 {
		b.n = min(perMinute, b.n+refill)
		b.at = now
	}
	if b.n < 1 {
		return false
	}
	b.n--
	return true
}

func (l *rateLimiter) sweep(now time.Time) {
	l.mu.Lock()
	l.sweepLocked(now)
	l.mu.Unlock()
}

func (l *rateLimiter) sweepLocked(now time.Time) {
	for k, b := range l.m {
		if now.Sub(b.at) > 30*time.Minute {
			delete(l.m, k)
		}
	}
}

// ---------------- 活跃时间 ----------------

// seenTracker 记录 token / 成员的最后活跃时间。每次请求都写文档库不划算，
// 先记在内存里，每 5 分钟批量落盘一次。
type seenTracker struct {
	mu      sync.Mutex
	tokens  map[string]time.Time
	members map[string]time.Time
}

func newSeenTracker() *seenTracker {
	return &seenTracker{tokens: map[string]time.Time{}, members: map[string]time.Time{}}
}

func (t *seenTracker) touchToken(id string, at time.Time) {
	t.mu.Lock()
	t.tokens[id] = at
	t.mu.Unlock()
}

func (t *seenTracker) touchMember(id string, at time.Time) {
	if id == "" {
		return
	}
	t.mu.Lock()
	t.members[id] = at
	t.mu.Unlock()
}

func (s *Server) flushSeen() {
	s.seen.mu.Lock()
	toks, mems := s.seen.tokens, s.seen.members
	s.seen.tokens, s.seen.members = map[string]time.Time{}, map[string]time.Time{}
	s.seen.mu.Unlock()
	if len(toks) == 0 && len(mems) == 0 {
		return
	}
	_ = s.update(func(st *state) error {
		for _, t := range st.tokens {
			if at, ok := toks[t.ID]; ok && at.After(t.LastSeen) {
				t.LastSeen = at
				if err := s.docs.Put(docToken, t.ID, t); err != nil {
					return err
				}
			}
		}
		for i := range st.cfg.Users {
			u := &st.cfg.Users[i]
			if at, ok := mems[u.ID]; ok && at.After(u.LastSeen) {
				u.LastSeen = at
			}
		}
		return nil
	})
}

// ---------------- token 接口 ----------------

func (s *Server) handleWhoami(w http.ResponseWriter, r *http.Request, p Principal) {
	st := s.load()
	out := map[string]any{
		"tokenId": p.TokenID, "kind": p.Kind, "role": p.Role, "scopes": p.Scopes,
		"teamId": p.TeamID, "memberId": p.MemberID, "deviceId": p.DeviceID, "email": p.Email, "name": p.Name,
		"projects": p.Projects, "serverVersion": Version, "serverTime": s.now(),
	}
	if t := st.team(p.TeamID); t != nil {
		out["team"] = t
	}
	if p.MemberID != "" {
		out["memberId"] = p.MemberID
	}
	if pol, ok := st.currentPolicy(p.TeamID); ok {
		out["policyVersion"] = pol.Version
	}
	writeJSON(w, out)
}

func (s *Server) handleTokens(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		st := s.load()
		list := []map[string]any{}
		for _, t := range st.tokens {
			if t.TeamID == p.TeamID {
				list = append(list, t.view())
			}
		}
		writeJSON(w, map[string]any{"tokens": list})
	case http.MethodPost:
		var in struct {
			MemberID string   `json:"memberId"`
			Email    string   `json:"email"`
			Role     string   `json:"role"`
			Label    string   `json:"label"`
			TTLDays  int      `json:"ttlDays"`
			Scopes   []string `json:"scopes"`
		}
		if !s.decode(w, r, &in, 1<<20) {
			return
		}
		secret, rec, err := s.createAPIToken(p, in.MemberID, in.Email, in.Role, in.Label, in.TTLDays, in.Scopes)
		if err != nil {
			fail(w, err.code, err.Error())
			return
		}
		s.audit(r, p, "token-create", rec.ID, "success")
		writeJSON(w, map[string]any{"token": secret, "record": rec.view()})
	default:
		fail(w, 405, "method not allowed")
	}
}

type httpError struct {
	code int
	msg  string
}

func (e *httpError) Error() string { return e.msg }

func errf(code int, msg string) *httpError { return &httpError{code: code, msg: msg} }

// createAPIToken 给成员（或团队）签发一枚长期 API token。明文只返回这一次。
func (s *Server) createAPIToken(p Principal, memberID, email, role, label string, ttlDays int, scopes []string) (string, *Token, *httpError) {
	role = ifEmptyStr(strings.ToLower(role), "member")
	switch role {
	case "admin", "finance", "owner", "member":
	default:
		return "", nil, errf(400, "role 只能是 admin / finance / owner / member")
	}
	st := s.load()
	member := st.user(memberID)
	if member == nil && email != "" {
		member = st.userByEmail(p.TeamID, email)
	}
	if (memberID != "" || email != "") && member == nil {
		return "", nil, errf(404, "成员不存在")
	}
	if member != nil {
		memberID = member.ID
		if role == "member" {
			role = ifEmptyStr(member.Role, "member")
		}
	}
	secret := newSecret()
	t := &Token{Secret: hashToken(secret), TeamID: p.TeamID, MemberID: memberID, Role: role, Kind: "api",
		Label: ifEmptyStr(label, "api"), CreatedBy: p.TokenID, CreatedAt: time.Now()}
	t.Scopes = roleScopes(role)
	for _, sc := range scopes {
		if validScope(sc) && !containsStr(t.Scopes, sc) {
			t.Scopes = append(t.Scopes, sc)
		}
	}
	if role != "member" && !containsStr(t.Scopes, "ingest") {
		t.Scopes = append(t.Scopes, "ingest")
	}
	if ttlDays > 0 {
		t.ExpiresAt = time.Now().AddDate(0, 0, ttlDays)
	}
	if err := s.update(func(nx *state) error { return nx.issueToken(t, s.docs) }); err != nil {
		return "", nil, errf(500, err.Error())
	}
	return secret, t, nil
}

var validScopes = map[string]bool{
	"ingest": true, "guard": true, "read:self": true, "read:team": true, "read:sessions": true,
	"read:finance": true, "write:finance": true, "manage:project": true,
}

func validScope(s string) bool { return validScopes[s] }

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Server) handleToken(w http.ResponseWriter, r *http.Request, p Principal) {
	id := pathID(r, "/api/v1/tokens/")
	st := s.load()
	var tok *Token
	for _, t := range st.tokens {
		if t.ID == id && t.TeamID == p.TeamID {
			tok = t
		}
	}
	if tok == nil {
		fail(w, 404, "token 不存在")
		return
	}
	switch {
	case r.Method == http.MethodDelete:
		if err := s.update(func(nx *state) error {
			if t := nx.tokens[tok.Secret]; t != nil {
				t.RevokedAt = time.Now()
				return s.docs.Put(docToken, t.ID, t)
			}
			return nil
		}); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "token-revoke", id, "success")
		writeJSON(w, map[string]any{"ok": true})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rotate"):
		secret := newSecret()
		var rec Token
		if err := s.update(func(nx *state) error {
			t := nx.tokens[tok.Secret]
			if t == nil {
				return nil
			}
			delete(nx.tokens, t.Secret)
			t.Secret = hashToken(secret)
			t.RevokedAt = time.Time{}
			t.CreatedAt = time.Now()
			t.CreatedBy = p.TokenID
			nx.tokens[t.Secret] = t
			rec = *t
			return s.docs.Put(docToken, t.ID, t)
		}); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "token-rotate", id, "success")
		writeJSON(w, map[string]any{"token": secret, "record": rec.view()})
	default:
		if r.Method == http.MethodGet {
			writeJSON(w, map[string]any{"token": tok.view()})
			return
		}
		fail(w, 405, "method not allowed")
	}
}
