package server

import (
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// ssoPending 是一次未完成的登录：state → nonce + PKCE verifier。
// state 防 CSRF，nonce 防 id_token 重放，PKCE 保证只有发起方能把 code 换成 token。
type ssoPending struct {
	Nonce    string
	Verifier string
	Created  time.Time
}

var ssoStates = struct {
	sync.Mutex
	m map[string]ssoPending
}{m: map[string]ssoPending{}}

// jwksCache 避免每次登录都拉一遍 IdP 的公钥（15 分钟够用）。
var jwksCache = struct {
	sync.Mutex
	url  string
	keys map[string]*rsa.PublicKey
	at   time.Time
}{}

func (s *Server) ssoConfig(w http.ResponseWriter, r *http.Request) {
	p, ok := s.identity(r)
	if !ok {
		fail(w, 401, "unauthorized")
		return
	}
	switch r.Method {
	case http.MethodGet:
		c := s.load().cfg.SSO
		c.ClientSecret = ""
		writeJSON(w, map[string]any{"config": c, "enabled": c.Enabled})
	case http.MethodPost, http.MethodPut:
		if !p.can("admin") {
			fail(w, 403, "forbidden: 需要 admin")
			return
		}
		var in SSOConfig
		if !s.decode(w, r, &in, 1<<20) {
			return
		}
		// 保留已存好的密钥：GET 出来的 config 已抹掉 secret，改别的字段时原样传回。
		if in.ClientSecret == "" {
			in.ClientSecret = s.load().cfg.SSO.ClientSecret
		}
		if in.Enabled && (in.ClientID == "" || in.ClientSecret == "" || in.AuthorizeURL == "" || in.TokenURL == "" || in.JWKSURL == "") {
			fail(w, 400, "启用 SSO 需要 clientId/clientSecret/authorizeUrl/tokenUrl/jwksUrl")
			return
		}
		if in.RoleGroups != nil {
			for g, role := range in.RoleGroups {
				if !validRole(role) {
					fail(w, 400, "RoleGroups 的角色只能是 admin/finance/owner/member: "+g)
					return
				}
			}
		}
		if in.DefaultRole != "" && !validRole(in.DefaultRole) {
			fail(w, 400, "defaultRole 只能是 admin/finance/owner/member")
			return
		}
		if err := s.update(func(nx *state) error {
			nx.cfg.SSO = in
			return s.saveConfig(nx.cfg)
		}); err != nil {
			s.writeErr(w, err)
			return
		}
		s.audit(r, p, "sso-config", in.Issuer, map[bool]string{true: "enabled", false: "disabled"}[in.Enabled])
		writeJSON(w, map[string]any{"ok": true, "enabled": in.Enabled})
	default:
		fail(w, 405, "method not allowed")
	}
}

// handleSSOAuthorize 发起登录：state + nonce + PKCE(S256) 全部带进授权链接。
func (s *Server) handleSSOAuthorize(w http.ResponseWriter, r *http.Request) {
	c := s.load().cfg.SSO
	if !c.Enabled || c.AuthorizeURL == "" {
		fail(w, http.StatusNotImplemented, "SSO 未配置。POST /api/v1/sso/config 启用。")
		return
	}
	state := randHex(16)
	nonce := randHex(16)
	verifier := randHex(32)
	challenge := s256Challenge(verifier)
	ssoStates.Lock()
	// 顺手清理 15 分钟前的残留。
	for k, v := range ssoStates.m {
		if time.Since(v.Created) > 15*time.Minute {
			delete(ssoStates.m, k)
		}
	}
	ssoStates.m[state] = ssoPending{Nonce: nonce, Verifier: verifier, Created: time.Now()}
	ssoStates.Unlock()

	q := url.Values{}
	q.Set("client_id", c.ClientID)
	q.Set("redirect_uri", c.RedirectURL)
	q.Set("response_type", "code")
	q.Set("scope", "openid email profile")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	target := c.AuthorizeURL
	if strings.Contains(target, "?") {
		target += "&" + q.Encode()
	} else {
		target += "?" + q.Encode()
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func s256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// handleSSOCallback 完成 OIDC 代码交换 → 验签 → 组映射 → JIT 建号 → 签发 token。
func (s *Server) handleSSOCallback(w http.ResponseWriter, r *http.Request) {
	st := s.load()
	c := st.cfg.SSO
	if !c.Enabled {
		fail(w, http.StatusNotImplemented, "SSO 未启用")
		return
	}
	code := r.URL.Query().Get("code")
	stateParam := r.URL.Query().Get("state")
	if code == "" || stateParam == "" {
		fail(w, 400, "缺少 code / state")
		return
	}
	ssoStates.Lock()
	pending, ok := ssoStates.m[stateParam]
	if ok {
		delete(ssoStates.m, stateParam)
	}
	ssoStates.Unlock()
	if !ok || time.Since(pending.Created) > 15*time.Minute {
		fail(w, 400, "state 无效或已过期")
		return
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", c.RedirectURL)
	form.Set("client_id", c.ClientID)
	form.Set("client_secret", c.ClientSecret)
	form.Set("code_verifier", pending.Verifier)

	resp, err := (&http.Client{Timeout: 20 * time.Second}).PostForm(c.TokenURL, form)
	if err != nil {
		fail(w, 502, "换取 token 失败: "+err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		fail(w, 502, fmt.Sprintf("IdP 返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	var tk struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tk); err != nil || tk.IDToken == "" {
		fail(w, 502, "IdP 未返回 id_token")
		return
	}
	claims, err := s.verifyIDToken(tk.IDToken, pending.Nonce)
	if err != nil {
		fail(w, 401, "id_token 验签失败: "+err.Error())
		return
	}

	// —— 身份解析 ——
	email := claimString(claims, "email")
	if email == "" {
		email = claimString(claims, "preferred_username")
	}
	if email == "" {
		fail(w, 401, "id_token 缺少 email")
		return
	}
	email = strings.ToLower(strings.TrimSpace(email))
	name := ifEmptyStr(claimString(claims, "name"), email)
	groups := claimList(claims, ifEmptyStr(c.GroupClaim, "groups"))

	// 组映射：IdP 是角色与团队归属的权威来源（配置了映射且命中时）。
	role, mappedRole := "", ""
	for _, g := range groups {
		if rl, hit := c.RoleGroups[g]; hit {
			mappedRole = rl
			break
		}
	}
	teamID := ""
	for _, g := range groups {
		if id, hit := c.TeamGroups[g]; hit {
			teamID = id
			break
		}
	}
	if teamID == "" {
		teamID = c.DefaultTeamID
	}
	if teamID == "" && len(st.cfg.Teams) > 0 {
		teamID = st.cfg.Teams[0].ID
	}
	if st.team(teamID) == nil {
		fail(w, 500, "SSO 映射到的团队不存在: "+teamID)
		return
	}

	// 按邮箱在全部团队里找成员（同一个人可能已在别的团队里建档）。
	var user *User
	err = s.update(func(nx *state) error {
		user = nx.userByEmailAll(email)
		if user != nil {
			// IdP 角色映射只降不升？不——IdP 是权威来源：命中映射就以映射为准，
			// 连同 scope 一起重新落 token。成员档案的 role 同步更新。
			user2 := nx.user(user.ID)
			if mappedRole != "" && user2 != nil && user2.Role != mappedRole {
				user2.Role = mappedRole
				user = user2
				for i := range nx.cfg.Users {
					if nx.cfg.Users[i].ID == user2.ID {
						nx.cfg.Users[i].Role = mappedRole
					}
				}
			}
			if user2 != nil && !user2.Active {
				return errf(403, "成员已停用: "+email)
			}
			role = ifEmptyStr(mappedRole, user.Role)
			return nil
		}
		// JIT：IdP 认识、Meter 不认识。
		if !c.justInTime() {
			return errf(403, "成员不存在且 JIT 关闭，请先经 SCIM 或管理员创建: "+email)
		}
		if t := nx.team(teamID); t != nil && nx.activeSeats(teamID) >= t.Seats {
			return errf(402, "seat limit reached")
		}
		role = ifEmptyStr(mappedRole, ifEmptyStr(c.DefaultRole, "member"))
		created := User{ID: "u_" + randHex(4), Email: email, Name: cleanText(name, 80),
			TeamID: teamID, Role: role, Active: true, CreatedAt: time.Now(), LastSeen: time.Now()}
		nx.cfg.Users = append(nx.cfg.Users, created)
		user = &created
		return nil
	})
	if err != nil {
		s.writeErr(w, err)
		return
	}

	// 签发短时 token（sso kind，默认 12h）。
	ttl := c.sessionTTL()
	plain := "mtr_sso_" + randHex(9)
	tok := Token{
		ID: "tk_" + randHex(6), Secret: hashToken(plain), TeamID: user.TeamID,
		MemberID: user.ID, Role: role, Scopes: roleScopes(role), Kind: "sso",
		Label: "sso:" + email, CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(ttl),
	}
	if err := s.update(func(nx *state) error { return nx.issueToken(&tok, s.docs) }); err != nil {
		fail(w, 500, err.Error())
		return
	}
	// LastSeen
	_ = s.update(func(nx *state) error {
		for i := range nx.cfg.Users {
			if nx.cfg.Users[i].ID == user.ID {
				nx.cfg.Users[i].LastSeen = time.Now()
			}
		}
		return nil
	})
	s.audit(r, Principal{TokenID: tok.ID, TeamID: user.TeamID, MemberID: user.ID, Kind: "sso"}, "sso-login",
		email+" role="+role+" team="+user.TeamID, "success")
	writeJSON(w, map[string]any{
		"token": plain, "tokenId": tok.ID, "role": role,
		"teamId": user.TeamID, "memberId": user.ID,
		"expiresIn":  int(ttl.Seconds()),
		"justInTime": user.CreatedAt.After(time.Now().Add(-time.Minute)),
		"teams":      mappedTeamNote(c, teamID),
	})
}

// userByEmailAll 在所有团队里按邮箱找成员（SSO 登录不做团队隔离：同一个人
// 不该因为被挪过团队就登不上来）。优先返回在册的活跃成员。
func (st *state) userByEmailAll(email string) *User {
	var fallback *User
	for i := range st.cfg.Users {
		if !strings.EqualFold(st.cfg.Users[i].Email, email) {
			continue
		}
		if st.cfg.Users[i].Active {
			return &st.cfg.Users[i]
		}
		if fallback == nil {
			fallback = &st.cfg.Users[i]
		}
	}
	return fallback
}

func mappedTeamNote(c SSOConfig, teamID string) string {
	for _, id := range c.TeamGroups {
		if id == teamID {
			return "group"
		}
	}
	if teamID == c.DefaultTeamID && c.DefaultTeamID != "" {
		return "default"
	}
	return "fallback"
}

func claimList(claims jwt.MapClaims, key string) []string {
	v, ok := claims[key]
	if !ok {
		return nil
	}
	switch t := v.(type) {
	case []any:
		out := []string{}
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return t
	case string:
		return []string{t}
	}
	return nil
}

func claimString(claims jwt.MapClaims, key string) string {
	if v, ok := claims[key]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

type jwkKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// verifyIDToken 验 RSA 签名 + iss/aud/nonce + 过期（jwt 库自带 exp 校验）。
func (s *Server) verifyIDToken(raw, nonce string) (jwt.MapClaims, error) {
	c := s.load().cfg.SSO
	if c.JWKSURL == "" {
		return nil, fmt.Errorf("未配置 jwksUrl")
	}
	keys, err := fetchJWKS(c.JWKSURL)
	if err != nil {
		return nil, err
	}
	token, err := jwt.Parse(raw, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodRSA); !ok {
			return nil, fmt.Errorf("不支持的签名算法 %v", t.Header["alg"])
		}
		kid, _ := t.Header["kid"].(string)
		if k, ok := keys[kid]; ok {
			return k, nil
		}
		if len(keys) == 1 {
			for _, k := range keys {
				return k, nil
			}
		}
		return nil, fmt.Errorf("找不到 kid=%s 的公钥", kid)
	})
	if err != nil || token == nil || !token.Valid {
		return nil, fmt.Errorf("token 无效: %v", err)
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return nil, fmt.Errorf("claims 解析失败")
	}
	if nonce != "" {
		if claimString(claims, "nonce") != nonce {
			return nil, fmt.Errorf("nonce 不匹配")
		}
	}
	iss := claimString(claims, "iss")
	if c.Issuer != "" && iss != "" && !strings.HasSuffix(iss, strings.TrimRight(c.Issuer, "/")) && !strings.HasPrefix(c.Issuer, iss) {
		return nil, fmt.Errorf("issuer 不匹配: %s", iss)
	}
	if c.ClientID != "" {
		switch aud := claims["aud"].(type) {
		case string:
			if aud != c.ClientID {
				return nil, fmt.Errorf("aud 不匹配")
			}
		case []any:
			ok := false
			for _, a := range aud {
				if fmt.Sprint(a) == c.ClientID {
					ok = true
				}
			}
			if !ok {
				return nil, fmt.Errorf("aud 不匹配")
			}
		}
	}
	return claims, nil
}

func fetchJWKS(u string) (map[string]*rsa.PublicKey, error) {
	jwksCache.Lock()
	if jwksCache.url == u && time.Since(jwksCache.at) < 15*time.Minute && len(jwksCache.keys) > 0 {
		defer jwksCache.Unlock()
		return jwksCache.keys, nil
	}
	jwksCache.Unlock()
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("JWKS %d", resp.StatusCode)
	}
	var set struct {
		Keys []jwkKey `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&set); err != nil {
		return nil, err
	}
	out := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" {
			continue
		}
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			continue
		}
		eb, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			continue
		}
		e := 0
		for _, b := range eb {
			e = e<<8 | int(b)
		}
		if e == 0 {
			continue
		}
		out[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: e}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("JWKS 没有可用的 RSA 公钥")
	}
	jwksCache.Lock()
	jwksCache.url, jwksCache.keys, jwksCache.at = u, out, time.Now()
	jwksCache.Unlock()
	return out, nil
}
