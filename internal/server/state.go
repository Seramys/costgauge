package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/store"
)

// 元数据文档的 kind。全部走 DocStore，JSON 目录 / SQLite / Postgres 行为一致。
const (
	docToken      = "token"
	docBinding    = "binding"
	docDevice     = "device"
	docEnroll     = "enroll"
	docBudget     = "budget"
	docPolicy     = "policy"
	docAlertRule  = "alert-rule"
	docAlertChan  = "alert-channel"
	docAlertMemo  = "alert-memo"
	docAlertEvent = "alert-event"
	docCostCtr    = "costcenter"
	docPool       = "pool"
	docRecommend  = "recommendation"
	docPricing    = "pricing"
	docReceipt    = "receipt"
	docClose      = "close"
	docInvoice    = "invoice"
	docFinding    = "findings"
	docYield      = "yield"
	docPlan       = "plan"
)

// state 是服务端的全部元数据。它不可变：每次写都 clone 一份、在拷贝上改、
// 持久化后原子替换指针。读方拿到的一定是完整的旧状态或完整的新状态，
// 所以所有读路径都不需要加锁，也不会出现「改了一半」的集合。
type state struct {
	cfg *Config

	tokens      map[string]*Token // key: sha256(明文)
	bindings    map[string][]Binding
	devices     map[string]Device
	enrolls     map[string]EnrollCode
	budgets     []Budget
	policies    map[string][]PolicyDoc
	alertRules  []AlertRule
	alertChans  []AlertChannel
	costcenters []CostCenter
	pools       []Pool
	recommends  []Recommendation
	pricing     PricingConfig
	alertMemo   map[string]alertMemo
}

func (st *state) clone() *state {
	c := *st
	c.cfg = cloneConfig(st.cfg)
	c.tokens = make(map[string]*Token, len(st.tokens))
	for k, v := range st.tokens {
		t := *v
		t.Scopes = append([]string(nil), v.Scopes...)
		c.tokens[k] = &t
	}
	c.bindings = make(map[string][]Binding, len(st.bindings))
	for k, v := range st.bindings {
		c.bindings[k] = append([]Binding(nil), v...)
	}
	c.devices = make(map[string]Device, len(st.devices))
	for k, v := range st.devices {
		c.devices[k] = v
	}
	c.enrolls = make(map[string]EnrollCode, len(st.enrolls))
	for k, v := range st.enrolls {
		c.enrolls[k] = v
	}
	c.budgets = append([]Budget(nil), st.budgets...)
	c.policies = make(map[string][]PolicyDoc, len(st.policies))
	for k, v := range st.policies {
		c.policies[k] = append([]PolicyDoc(nil), v...)
	}
	c.alertRules = append([]AlertRule(nil), st.alertRules...)
	c.alertChans = append([]AlertChannel(nil), st.alertChans...)
	c.costcenters = append([]CostCenter(nil), st.costcenters...)
	c.pools = append([]Pool(nil), st.pools...)
	c.recommends = append([]Recommendation(nil), st.recommends...)
	c.alertMemo = make(map[string]alertMemo, len(st.alertMemo))
	for k, v := range st.alertMemo {
		c.alertMemo[k] = v
	}
	return &c
}

func cloneConfig(c *Config) *Config {
	n := *c
	n.Teams = append([]Team(nil), c.Teams...)
	n.Users = make([]User, len(c.Users))
	for i, u := range c.Users {
		n.Users[i] = u
		n.Users[i].Projects = append([]string(nil), u.Projects...)
	}
	n.SSO.RoleGroups = cloneStrMap(c.SSO.RoleGroups)
	n.SSO.TeamGroups = cloneStrMap(c.SSO.TeamGroups)
	return &n
}

func cloneStrMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// update 是唯一的写路径：拷贝一份状态、在拷贝上改、持久化、最后原子替换。
// fn 里只应该改传进来的 st，并通过 s.docs / s.saveConfig 落盘；返回错误时
// 整个写事务作废，内存状态不变。
func (s *Server) update(fn func(st *state) error) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	next := s.load().clone()
	if err := fn(next); err != nil {
		return err
	}
	s.st.Store(next)
	// 用户 / 团队住在 config.json 里；任何一次写状态后都落盘，重启不丢人。
	// 文件很小（几个 KB），成本远小于同批的事件落盘；原子写失败不回滚内存，
	// 下一次写会再试。
	if err := s.saveConfig(next.cfg); err != nil {
		return err
	}
	return nil
}

// loadState 从配置与文档库重建全部元数据。
func (s *Server) loadState(cfg *Config) (*state, error) {
	st := &state{
		cfg:    cfg,
		tokens: map[string]*Token{}, bindings: map[string][]Binding{}, devices: map[string]Device{},
		enrolls: map[string]EnrollCode{}, policies: map[string][]PolicyDoc{}, alertMemo: map[string]alertMemo{},
	}
	toks, err := store.LoadDocs[Token](s.docs, docToken)
	if err != nil {
		return nil, err
	}
	for i := range toks {
		toks[i].Scopes = normScopes(&toks[i])
		st.tokens[toks[i].Secret] = &toks[i]
	}
	binds, err := store.LoadDocs[Binding](s.docs, docBinding)
	if err != nil {
		return nil, err
	}
	for _, b := range binds {
		st.bindings[b.DeviceID] = append(st.bindings[b.DeviceID], b)
	}
	for id := range st.bindings {
		list := st.bindings[id]
		sort.Slice(list, func(i, j int) bool { return list[i].From.Before(list[j].From) })
	}
	devs, err := store.LoadDocs[Device](s.docs, docDevice)
	if err != nil {
		return nil, err
	}
	for _, d := range devs {
		st.devices[d.ID] = d
	}
	codes, err := store.LoadDocs[EnrollCode](s.docs, docEnroll)
	if err != nil {
		return nil, err
	}
	for _, c := range codes {
		st.enrolls[c.Code] = c
	}
	if st.budgets, err = store.LoadDocs[Budget](s.docs, docBudget); err != nil {
		return nil, err
	}
	if st.budgets == nil {
		st.budgets = []Budget{}
	}
	pols, err := store.LoadDocs[PolicyDoc](s.docs, docPolicy)
	if err != nil {
		return nil, err
	}
	st.policies = map[string][]PolicyDoc{}
	for _, p := range pols {
		st.policies[p.TeamID] = append(st.policies[p.TeamID], p)
	}
	for id := range st.policies {
		list := st.policies[id]
		sort.Slice(list, func(i, j int) bool { return list[i].Version < list[j].Version })
	}
	if st.alertRules, err = store.LoadDocs[AlertRule](s.docs, docAlertRule); err != nil {
		return nil, err
	}
	if st.alertRules == nil {
		st.alertRules = []AlertRule{}
	}
	if st.alertChans, err = store.LoadDocs[AlertChannel](s.docs, docAlertChan); err != nil {
		return nil, err
	}
	if st.alertChans == nil {
		st.alertChans = []AlertChannel{}
	}
	if st.costcenters, err = store.LoadDocs[CostCenter](s.docs, docCostCtr); err != nil {
		return nil, err
	}
	if st.costcenters == nil {
		st.costcenters = []CostCenter{}
	}
	if st.pools, err = store.LoadDocs[Pool](s.docs, docPool); err != nil {
		return nil, err
	}
	if st.pools == nil {
		st.pools = []Pool{}
	}
	if st.recommends, err = store.LoadDocs[Recommendation](s.docs, docRecommend); err != nil {
		return nil, err
	}
	if st.recommends == nil {
		st.recommends = []Recommendation{}
	}
	_, _ = s.docs.Get(docPricing, "server", &st.pricing)
	memos, err := store.LoadDocs[alertMemo](s.docs, docAlertMemo)
	if err != nil {
		return nil, err
	}
	cut := time.Now().AddDate(0, 0, -400)
	for _, m := range memos {
		if m.FiredAt.After(cut) {
			st.alertMemo[m.Key] = m
		}
	}
	return st, nil
}

// migrateLegacy 把 v1 的明文 token（config.json）、budgets.json、devices.json 迁进文档库。
// 幂等：迁完写 migrated.json 标记，之后不再碰这些旧文件。
func (s *Server) migrateLegacy() error {
	marker := filepath.Join(s.data, "migrated.json")
	if data, err := os.ReadFile(marker); err == nil && strings.Contains(string(data), `"v": 2`) {
		return nil
	}
	err := s.update(func(nx *state) error {
		c := nx.cfg
		for tok, teamRef := range c.Tokens {
			if len(tok) < 8 || c.AdminTokens == nil && c.Tokens == nil {
				continue
			}
			teamID := teamRef
			if nx.team(teamID) == nil {
				// 旧格式：值曾是团队名
				teamID = ""
				for _, t := range c.Teams {
					if t.Name == teamRef {
						teamID = t.ID
					}
				}
				if teamID == "" && len(c.Teams) > 0 {
					teamID = c.Teams[0].ID
				}
			}
			role := "member"
			if c.AdminTokens[tok] {
				role = "admin"
			}
			t := &Token{ID: "tk_" + randHex(5), Secret: hashToken(tok), TeamID: teamID, Role: role, Kind: "legacy",
				Label: "从 config.json 迁入", CreatedBy: "migration", CreatedAt: time.Now()}
			t.Scopes = roleScopes(role)
			if role != "admin" {
				// 旧的非管理员 token 一直是「能上报、能看团队」的设备 token
				t.Scopes = append(t.Scopes, "ingest", "guard")
			}
			if _, exists := nx.tokens[t.Secret]; !exists {
				nx.tokens[t.Secret] = t
				if err := s.docs.Put(docToken, t.ID, t); err != nil {
					return err
				}
			}
		}
		c.Tokens, c.AdminTokens = nil, nil

		// budgets.json → budget 文档
		if len(nx.budgets) == 0 {
			if data, err := os.ReadFile(filepath.Join(s.data, "budgets.json")); err == nil {
				var old []Budget
				if json.Unmarshal(data, &old) == nil {
					teamID := ""
					if len(c.Teams) > 0 {
						teamID = c.Teams[0].ID
					}
					for _, b := range old {
						if b.Limit <= 0 {
							continue
						}
						b.ID = "b_" + randHex(4)
						if b.TeamID == "" {
							b.TeamID = teamID
						}
						if b.Scope == "global" {
							b.Scope = "team"
						}
						if b.Period == "" {
							b.Period = "month"
						}
						if b.Warn <= 0 {
							b.Warn = 80
						}
						b.CreatedAt, b.UpdatedAt = time.Now(), time.Now()
						if err := nx.putBudget(b, s.docs); err != nil {
							return err
						}
					}
				}
			}
		}
		// devices.json → device 文档
		if len(nx.devices) == 0 {
			if data, err := os.ReadFile(filepath.Join(s.data, "devices.json")); err == nil {
				var old map[string]Device
				if json.Unmarshal(data, &old) == nil {
					for id, d := range old {
						if id == "" {
							continue
						}
						d.ID = id
						nx.devices[id] = d
						if err := s.docs.Put(docDevice, id, d); err != nil {
							return err
						}
					}
				}
			}
		}
		return s.saveConfig(c)
	})
	if err != nil {
		return err
	}
	return os.WriteFile(marker, []byte("{\n  \"v\": 2\n}\n"), 0o600)
}

// ---------------- 只读查询 ----------------

func (st *state) team(id string) *Team {
	for i := range st.cfg.Teams {
		if st.cfg.Teams[i].ID == id {
			return &st.cfg.Teams[i]
		}
	}
	return nil
}

func (st *state) user(id string) *User {
	for i := range st.cfg.Users {
		if st.cfg.Users[i].ID == id {
			return &st.cfg.Users[i]
		}
	}
	return nil
}

func (st *state) userByEmail(teamID, email string) *User {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return nil
	}
	for i := range st.cfg.Users {
		u := &st.cfg.Users[i]
		if u.TeamID == teamID && strings.EqualFold(strings.TrimSpace(u.Email), email) {
			return u
		}
	}
	return nil
}

// activeSeats 统计在册成员数（停用的、并入他人的不算）。
func (st *state) activeSeats(teamID string) int {
	n := 0
	for i := range st.cfg.Users {
		if u := &st.cfg.Users[i]; u.TeamID == teamID && u.Active {
			n++
		}
	}
	return n
}

func (st *state) memberName(id string) string {
	if u := st.user(id); u != nil {
		return ifEmptyStr(u.Name, u.Email)
	}
	return ""
}

func (st *state) teamBudgets(teamID string) []Budget {
	out := []Budget{}
	for _, b := range st.budgets {
		if b.TeamID == teamID {
			out = append(out, b)
		}
	}
	return out
}

func (st *state) budget(id string) *Budget {
	for i := range st.budgets {
		if st.budgets[i].ID == id {
			return &st.budgets[i]
		}
	}
	return nil
}

func (st *state) putBudget(b Budget, ds store.DocStore) error {
	for i := range st.budgets {
		if st.budgets[i].ID == b.ID {
			st.budgets[i] = b
			return ds.Put(docBudget, b.ID, b)
		}
	}
	st.budgets = append(st.budgets, b)
	return ds.Put(docBudget, b.ID, b)
}

func (st *state) dropBudget(id string, ds store.DocStore) error {
	kept := st.budgets[:0]
	for _, b := range st.budgets {
		if b.ID != id {
			kept = append(kept, b)
		}
	}
	st.budgets = kept
	return ds.Delete(docBudget, id)
}

// currentPolicy 返回团队当前生效的策略版本。
func (st *state) currentPolicy(teamID string) (PolicyDoc, bool) {
	list := st.policies[teamID]
	if len(list) == 0 {
		return PolicyDoc{}, false
	}
	return list[len(list)-1], true
}

func policyKey(teamID string, version int) string {
	return teamID + "|" + fmt.Sprintf("%06d", version)
}

func (st *state) putPolicy(doc PolicyDoc, ds store.DocStore) error {
	if doc.Rules == nil {
		doc.Rules = []Rule{}
	}
	list := st.policies[doc.TeamID]
	replaced := false
	for i := range list {
		if list[i].Version == doc.Version {
			list[i] = doc
			replaced = true
		}
	}
	if !replaced {
		list = append(list, doc)
		sort.Slice(list, func(i, j int) bool { return list[i].Version < list[j].Version })
	}
	st.policies[doc.TeamID] = list
	return ds.Put(docPolicy, policyKey(doc.TeamID, doc.Version), doc)
}

// issueToken 把一枚 token 写进状态与文档库。Secret 必须已经是 sha256 哈希。
func (st *state) issueToken(t *Token, ds store.DocStore) error {
	if t.ID == "" {
		t.ID = "tk_" + randHex(6)
	}
	if len(t.Scopes) == 0 {
		t.Scopes = roleScopes(t.Role)
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	st.tokens[t.Secret] = t
	return ds.Put(docToken, t.ID, t)
}

// bindingAt 返回设备在 t 时刻的归属。早于第一段区间的事件归第一任——设备登记
// 之前的历史属于把它带进团队的人；晚于最后一段的由调用方按当前上传者兜底。
func (st *state) bindingAt(deviceID string, t time.Time) (Binding, bool) {
	list := st.bindings[deviceID]
	for i := range list {
		b := list[i]
		if !t.Before(b.From) && (b.To.IsZero() || t.Before(b.To)) {
			return b, true
		}
	}
	if len(list) > 0 && t.Before(list[0].From) {
		return list[0], true
	}
	return Binding{}, false
}

// currentBinding 返回设备当前生效的归属。
func (st *state) currentBinding(deviceID string) (Binding, bool) {
	list := st.bindings[deviceID]
	for i := range list {
		if list[i].To.IsZero() {
			return list[i], true
		}
	}
	return Binding{}, false
}

// deviceTokens 返回绑定在设备上的 token（入队签发的）。
func (st *state) deviceTokens(deviceID string) []*Token {
	out := []*Token{}
	for _, t := range st.tokens {
		if t.DeviceID == deviceID {
			out = append(out, t)
		}
	}
	return out
}

func (st *state) memberTokens(memberID string) []*Token {
	out := []*Token{}
	for _, t := range st.tokens {
		if t.MemberID == memberID {
			out = append(out, t)
		}
	}
	return out
}

func (st *state) channel(id string) *AlertChannel {
	for i := range st.alertChans {
		if st.alertChans[i].ID == id {
			return &st.alertChans[i]
		}
	}
	return nil
}

func (st *state) costcenter(id string) *CostCenter {
	for i := range st.costcenters {
		if st.costcenters[i].ID == id {
			return &st.costcenters[i]
		}
	}
	return nil
}
