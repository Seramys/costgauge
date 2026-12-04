package server

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	_ "time/tzdata"

	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/store"
)

// Version 是 meterd 的实现版本，出现在 whoami / bundle 与审计记录里。
const Version = "1.0.0"

type Team struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Plan      string    `json:"plan"` // starter | team | business
	Seats     int       `json:"seats"`
	CreatedAt time.Time `json:"createdAt"`
}

// User 是团队成员。Role 决定能看什么、能改什么：
//
//	admin   全部；finance 账单/关账/对账与汇总口径（不看会话明细）；
//	owner   团队汇总 + 会话明细 + 自己名下项目的预算；member 只有自己的数据。
type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	TeamID    string    `json:"teamId"`
	Role      string    `json:"role"` // admin | finance | owner | member
	Active    bool      `json:"active"`
	Projects  []string  `json:"projects,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	LastSeen  time.Time `json:"lastSeen,omitempty"`
	// DeactivatedAt 记录停用时间。席位账单按「当月在册的天数」算，
	// 直接删人会让历史事件的归属断掉，所以停用一律软删除。
	DeactivatedAt time.Time `json:"deactivatedAt,omitempty"`
}

type SSOConfig struct {
	Enabled      bool   `json:"enabled"`
	Issuer       string `json:"issuer,omitempty"`
	ClientID     string `json:"clientId,omitempty"`
	ClientSecret string `json:"clientSecret,omitempty"`
	RedirectURL  string `json:"redirectUrl,omitempty"`
	AuthorizeURL string `json:"authorizeUrl,omitempty"`
	TokenURL     string `json:"tokenUrl,omitempty"`
	JWKSURL      string `json:"jwksUrl,omitempty"`

	// GroupClaim 是 IdP 放用户组的 claim 名，默认 groups。
	GroupClaim string `json:"groupClaim,omitempty"`
	// RoleGroups 把组映射到角色，如 {"meter-admins":"admin","finance":"finance"}。
	// IdP 是角色的权威来源：登录命中映射就以 IdP 为准。
	RoleGroups map[string]string `json:"roleGroups,omitempty"`
	// TeamGroups 把组映射到团队 ID；没命中映射的成员进 DefaultTeamID。
	TeamGroups    map[string]string `json:"teamGroups,omitempty"`
	DefaultTeamID string            `json:"defaultTeamId,omitempty"`
	DefaultRole   string            `json:"defaultRole,omitempty"`
	// JustInTime 为 false 时，IdP 里认识但 Meter 里不存在的人一律拒绝，
	// 成员必须先经 SCIM 或管理员创建。默认 true。
	JustInTime *bool `json:"justInTime,omitempty"`
	// SessionTTLHours 是 SSO 签发的 token 有效期，默认 12 小时。
	SessionTTLHours int `json:"sessionTtlHours,omitempty"`
}

func (c SSOConfig) justInTime() bool { return c.JustInTime == nil || *c.JustInTime }

func (c SSOConfig) sessionTTL() time.Duration {
	if c.SessionTTLHours <= 0 {
		return 12 * time.Hour
	}
	return time.Duration(c.SessionTTLHours) * time.Hour
}

type Config struct {
	Listen  string    `json:"listen"`
	Teams   []Team    `json:"teams"`
	Users   []User    `json:"users"`
	SSO     SSOConfig `json:"sso"`
	Version string    `json:"version"`

	// Tokens / AdminTokens 是 v1 的明文 token 表。启动时迁入 token 文档库
	// （只存 sha256 哈希、带作用域与有效期）之后清空，配置里不再留明文。
	Tokens      map[string]string `json:"tokens,omitempty"`
	AdminTokens map[string]bool   `json:"adminTokens,omitempty"`
}

// Device 是一台上报设备。TeamID / MemberID 是当前归属，历史归属看 Binding。
type Device struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	TeamID    string    `json:"teamId"`
	Team      string    `json:"team,omitempty"`
	MemberID  string    `json:"memberId,omitempty"`
	Member    string    `json:"member,omitempty"`
	Version   string    `json:"version,omitempty"`
	OS        string    `json:"os,omitempty"`
	FirstSeen time.Time `json:"firstSeen,omitempty"`
	LastSeen  time.Time `json:"lastSeen"`
	Events    int       `json:"events"`
	CostUSD   float64   `json:"costUsd"`
	// GatewayTotals 记录这台设备的网关聚合行是否计入合计（include）。
	GatewayTotals string `json:"gatewayTotals,omitempty"`
	Status        string `json:"status"` // active | stale | revoked
}

// Options 是启动参数。Run 从命令行填充，测试直接构造。
type Options struct {
	Listen            string
	DataDir           string
	DB                string // "" JSONL；"sqlite:<path>"；其他按 Postgres DSN
	Token             string // --token：指定的管理员 token；留空则首次启动自动生成
	Team              string
	Seats             int
	TZ                string // 账期边界用的时区，默认服务器本地时区
	SnapshotMax       int    // 内存事件快照上限，超出部分查询时回落到存储层
	PolicyTTLDays     int    // 策略签名有效期，过期后客户端回落本地默认策略
	CORS              []string
	AlertEvery        time.Duration
	SMTPURL           string
	AllowPrivateHooks bool // 允许告警 webhook 指向内网地址
	NoBackground      bool // 不启动后台任务（测试用）
	Quiet             bool // 不打印启动横幅
}

func (o Options) corsOK(origin string) bool {
	for _, c := range o.CORS {
		if c == "*" || strings.EqualFold(strings.TrimSpace(c), origin) {
			return true
		}
	}
	return false
}

type Server struct {
	opts   Options
	data   string
	events store.Backend
	docs   store.DocStore
	loc    *time.Location

	st  atomic.Pointer[state]
	wmu sync.Mutex // 串行化写事务：拷贝 → 修改 → 持久化 → 原子替换
	ing sync.Mutex // 串行化入库的去重-落库-入缓存，以及全量改写

	ledger *ledger

	priv ed25519.PrivateKey
	pub  ed25519.PublicKey

	limiter  *rateLimiter
	seen     *seenTracker
	status   *statusCache
	auditLog *auditLog

	alertKick chan string // 有新事件入账的团队，告警评估异步跟进
	stop      chan struct{}
	bg        sync.WaitGroup
	hooks     *hookSender
	mailer    *mailer
}

func planPrice(plan string) float64 {
	switch plan {
	case "business":
		return 12
	case "team":
		return 6
	default:
		return 0
	}
}

// retentionFor 返回套餐默认的事件保留天数（starter 90 天 / team 396 天 / business 1095 天）。
func retentionFor(plan string) int {
	switch plan {
	case "business":
		return 1095
	case "team":
		return 396
	default:
		return 90
	}
}

func Run(args []string) error {
	fs := flag.NewFlagSet("meterd", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:8788", "监听地址")
	dataDir := fs.String("data", "", "数据目录（默认 ~/.meter-server）")
	token := fs.String("token", "", "指定管理员 token；留空则首次启动自动生成并保存到 <data>/admin-token")
	team := fs.String("team", "", "首个团队的显示名")
	seats := fs.Int("seats", 0, "首个团队的席位上限（0 保持不变）")
	dbDSN := fs.String("db", os.Getenv("METER_DATABASE_URL"), "事件库：留空 JSONL；sqlite:<path> 单机嵌入式；否则按 Postgres DSN")
	tz := fs.String("tz", "", "账期边界（日/周/月/季）使用的时区，如 Asia/Shanghai；默认服务器本地时区")
	snap := fs.Int("snapshot-max", 250000, "内存事件快照上限；更早的数据查询时从存储层读取")
	ttl := fs.Int("policy-ttl-days", 365, "策略签名有效期（天），到期需重新发布")
	cors := fs.String("cors", "", "允许跨域访问的 Origin，逗号分隔；默认只允许同源")
	alertEvery := fs.Duration("alert-every", 5*time.Minute, "告警评估间隔")
	smtp := fs.String("smtp-url", os.Getenv("METER_SMTP_URL"), "邮件告警的 SMTP 地址：smtp://user:pass@host:587")
	privateHooks := fs.Bool("allow-private-webhooks", false, "允许告警 webhook 指向内网/本机地址")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var corsList []string
	for _, c := range strings.Split(*cors, ",") {
		if c = strings.TrimSpace(c); c != "" {
			corsList = append(corsList, c)
		}
	}
	s, err := New(Options{
		Listen: *listen, DataDir: *dataDir, DB: *dbDSN, Token: *token, Team: *team, Seats: *seats, TZ: *tz,
		SnapshotMax: *snap, PolicyTTLDays: *ttl, CORS: corsList, AlertEvery: *alertEvery, SMTPURL: *smtp,
		AllowPrivateHooks: *privateHooks,
	})
	if err != nil {
		return err
	}
	return s.Serve()
}

// New 初始化服务端：存储、密钥、状态迁移、引导 token、事件快照。不监听端口。
func New(o Options) (*Server, error) {
	dir := o.DataDir
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".meter-server")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	loc := time.Local
	if o.TZ != "" {
		l, err := time.LoadLocation(o.TZ)
		if err != nil {
			return nil, fmt.Errorf("时区 %q 无效: %w", o.TZ, err)
		}
		loc = l
	}
	if o.PolicyTTLDays <= 0 {
		o.PolicyTTLDays = 365
	}
	if o.SnapshotMax <= 0 {
		o.SnapshotMax = 250000
	}
	if o.AlertEvery <= 0 {
		o.AlertEvery = 5 * time.Minute
	}
	cfg := loadConfig(dir)
	engine, err := store.OpenEngine(dir, o.DB)
	if err != nil {
		return nil, fmt.Errorf("存储初始化失败: %w", err)
	}
	s := &Server{
		opts: o, data: dir, events: engine.Events, docs: engine.Docs, loc: loc,
		limiter: newRateLimiter(), seen: newSeenTracker(), status: newStatusCache(),
		hooks: newHookSender(o.AllowPrivateHooks), mailer: newMailer(o.SMTPURL),
		alertKick: make(chan string, 256), stop: make(chan struct{}),
	}
	if err := s.loadKeys(); err != nil {
		return nil, err
	}
	pricing.Init(dir)
	st, err := s.loadState(cfg)
	if err != nil {
		return nil, err
	}
	s.st.Store(st)
	if err := s.migrateLegacy(); err != nil {
		return nil, fmt.Errorf("旧数据迁移失败: %w", err)
	}
	if err := s.bootstrap(); err != nil {
		return nil, err
	}
	s.applyPricing(s.load().pricing)
	if err := s.loadLedger(); err != nil {
		return nil, fmt.Errorf("事件加载失败: %w", err)
	}
	if s.auditLog, err = openAudit(filepath.Join(dir, "audit.jsonl")); err != nil {
		return nil, err
	}
	return s, nil
}

// Close 停掉后台任务并落盘最后一批活跃时间。
func (s *Server) Close() {
	close(s.stop)
	s.bg.Wait()
	s.flushSeen()
	s.auditLog.close()
	_ = s.events.Close()
	_ = s.docs.Close()
}

func (s *Server) load() *state { return s.st.Load() }

// bootstrap 保证「至少有一个团队、一个管理员、一枚管理员 token、一套默认策略」。
// 只在没有任何 token 时生成新的管理员 token——明文只在这一次打印，并写到
// <data>/admin-token（0600），之后请把它挪到密码管理器并删掉该文件。
func (s *Server) bootstrap() error {
	first := len(s.load().tokens) == 0
	var secret, teamName, teamID string
	err := s.update(func(st *state) error {
		c := st.cfg
		if len(c.Teams) == 0 {
			c.Teams = append(c.Teams, Team{ID: "t_" + randHex(4), Name: ifEmptyStr(s.opts.Team, "My Team"), Plan: "team", Seats: 20, CreatedAt: time.Now()})
		}
		t := &c.Teams[0]
		if s.opts.Team != "" {
			t.Name = s.opts.Team
		}
		if s.opts.Seats > 0 {
			t.Seats = s.opts.Seats
		}
		teamName, teamID = t.Name, t.ID
		if len(c.Users) == 0 {
			c.Users = append(c.Users, User{ID: "u_" + randHex(4), Email: "admin@local", Name: "Admin", TeamID: t.ID, Role: "admin", Active: true, CreatedAt: time.Now()})
		}
		// 管理员 token：--token 指定的幂等登记为管理员；否则首次启动生成。
		if s.opts.Token != "" {
			if tk := st.tokens[hashToken(s.opts.Token)]; tk != nil {
				tk.Role, tk.Kind = "admin", ifEmptyStr(tk.Kind, "bootstrap")
				tk.Scopes = roleScopes("admin")
				tk.RevokedAt, tk.ExpiresAt = time.Time{}, time.Time{}
				if err := s.docs.Put(docToken, tk.ID, tk); err != nil {
					return err
				}
			} else {
				secret = s.opts.Token
				if err := st.issueToken(&Token{Secret: hashToken(secret), TeamID: t.ID, Role: "admin", Kind: "bootstrap", Label: "bootstrap admin"}, s.docs); err != nil {
					return err
				}
			}
		} else if first {
			secret = newSecret()
			if err := st.issueToken(&Token{Secret: hashToken(secret), TeamID: t.ID, Role: "admin", Kind: "bootstrap", Label: "bootstrap admin"}, s.docs); err != nil {
				return err
			}
		}
		for _, tm := range c.Teams {
			if err := seedTeamDefaults(st, tm, s.docs); err != nil {
				return err
			}
		}
		return s.saveConfig(c)
	})
	if err != nil {
		return err
	}
	if secret != "" && s.opts.Token == "" {
		if err := os.WriteFile(filepath.Join(s.data, "admin-token"), []byte(secret+"\n"), 0o600); err != nil {
			return err
		}
	}
	if !s.opts.Quiet {
		s.banner(teamName, teamID, secret)
	}
	return nil
}

// seedTeamDefaults 给没有策略 / 预算 / 告警规则的团队补一套默认值。
func seedTeamDefaults(st *state, t Team, ds store.DocStore) error {
	if len(st.policies[t.ID]) == 0 {
		doc := PolicyDoc{TeamID: t.ID, Version: 1, UpdatedAt: time.Now(), UpdatedBy: "system", NotBefore: time.Now(),
			NotAfter: time.Now().AddDate(0, 0, 14), Rules: defaultRules(), Note: "初始策略（14 天后需管理员确认并重新发布）"}
		if err := st.putPolicy(doc, ds); err != nil {
			return err
		}
	}
	if len(st.teamBudgets(t.ID)) == 0 {
		limit := float64(t.Seats) * 100
		if limit <= 0 {
			limit = 2000
		}
		b := Budget{ID: "b_" + randHex(4), TeamID: t.ID, Name: "团队月度预算", Scope: "team", Period: "month",
			Limit: limit, Warn: 80, Block: false, CreatedBy: "system", CreatedAt: time.Now(), UpdatedAt: time.Now()}
		if err := st.putBudget(b, ds); err != nil {
			return err
		}
	}
	// 默认告警规则：预算预警/超支、花费飙升、设备静默、未计价占比、策略临期。
	// 文档库和内存 state 都要落：否则要等重启才会生效。
	if len(st.alertRules) == 0 {
		for _, rule := range defaultAlertRules(t.ID) {
			if err := ds.Put(docAlertRule, rule.ID, rule); err != nil {
				return err
			}
			st.alertRules = append(st.alertRules, rule)
		}
	}
	return nil
}

func (s *Server) banner(teamName, teamID, secret string) {
	t := s.load().team(teamID)
	if t == nil {
		return
	}
	backend := "JSONL"
	switch {
	case strings.HasPrefix(s.opts.DB, "sqlite:"):
		backend = "SQLite " + strings.TrimPrefix(s.opts.DB, "sqlite:")
	case s.opts.DB != "":
		backend = "Postgres"
	}
	fmt.Printf("Meter Server %s · %s\n", Version, s.opts.Listen)
	fmt.Printf("  团队    %s (%s)\n", teamName, teamID)
	fmt.Printf("  席位    %d · 套餐 %s · 时区 %s\n", t.Seats, t.Plan, s.loc.String())
	fmt.Printf("  数据    %s · %s · 价目表 v%d\n", s.data, backend, pricing.Version())
	if secret != "" {
		fmt.Printf("  管理员 Token（只显示这一次，已写入 %s）\n", filepath.Join(s.data, "admin-token"))
		fmt.Printf("      %s\n", secret)
	} else if s.opts.Token == "" {
		fmt.Printf("  管理员 Token  见 %s\n", filepath.Join(s.data, "admin-token"))
	}
	fmt.Printf("  管理员接入  meter link --server http://%s --token <管理员 token>\n", s.opts.Listen)
	fmt.Printf("  成员接入    meter link --server http://%s --code <入队码>   （meter team enroll-code 创建）\n", s.opts.Listen)
}

func (s *Server) Serve() error {
	mux := s.routes()
	log.Printf("listening on %s", s.opts.Listen)
	if !s.opts.NoBackground {
		s.startBackground()
	}
	srv := &http.Server{Addr: s.opts.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	return srv.ListenAndServe()
}

// startBackground 启动周期任务：告警评估、活跃时间落盘、限流表清理、保留期清理。
func (s *Server) startBackground() {
	s.bg.Add(2)
	go s.alertLoop()
	go func() {
		defer s.bg.Done()
		flush := time.NewTicker(5 * time.Minute)
		retention := time.NewTicker(6 * time.Hour)
		defer flush.Stop()
		defer retention.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-flush.C:
				s.flushSeen()
				s.limiter.sweep(time.Now())
			case <-retention.C:
				s.pruneRetention()
			}
		}
	}()
}

func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("/", s.handleWeb)

	mux.Handle("/api/v1/whoami", s.route("read:self", s.handleWhoami))

	// token 生命周期
	mux.Handle("/api/v1/tokens", s.route("admin", s.handleTokens))
	mux.Handle("/api/v1/tokens/", s.route("admin", s.handleToken))

	// 入队 / 成员 / 设备
	mux.Handle("/api/v1/enroll", s.anon(func(w http.ResponseWriter, r *http.Request) { s.handleEnroll(w, r) }, 10))
	mux.Handle("/api/v1/enroll-codes", s.route("admin", s.handleEnrollCodes))
	mux.Handle("/api/v1/enroll-codes/", s.route("admin", s.handleEnrollCode))
	mux.Handle("/api/v1/devices", s.route("read:team", s.handleDevices))
	mux.Handle("/api/v1/devices/", s.route("read:team", s.handleDevice))
	mux.Handle("/api/v1/users", s.route("read:team", s.handleUsers))
	mux.Handle("/api/v1/users/", s.route("read:team", s.handleUser))
	mux.Handle("/api/v1/members", s.route("read:team", s.handleUsers))
	mux.Handle("/api/v1/members/", s.route("read:team", s.handleUser))
	mux.Handle("/api/v1/teams", s.route("read:self", s.handleTeams))

	// 账本
	mux.Handle("/api/v1/ingest", s.route("ingest", s.handleIngest))
	mux.Handle("/api/v1/summary", s.route("read:self", s.handleSummary))
	mux.Handle("/api/v1/usage", s.route("read:self", s.handleUsage))
	mux.Handle("/api/v1/events", s.route("read:sessions", s.handleEvents))
	mux.Handle("/api/v1/sessions", s.route("read:sessions", s.handleSessions))
	mux.Handle("/api/v1/events/reprice", s.route("admin", s.handleReprice))
	mux.Handle("/api/v1/pricing", s.route("read:team", s.handlePricing))
	mux.Handle("/api/v1/findings", s.route("ingest", s.handleFindings))
	mux.Handle("/api/v1/yield", s.route("ingest", s.handleYieldUpload))
	mux.Handle("/api/v1/yield/report", s.route("read:team", s.handleYieldReport))
	mux.Handle("/api/v1/optimize", s.route("read:team", s.handleOptimize))
	mux.Handle("/api/v1/recommendations", s.route("read:self", s.handleRecommendations))
	// 单条处置走子路径（POST {status}）；缺了这条，POST 会被 ServeMux 301 成列表 GET。
	mux.Handle("/api/v1/recommendations/", s.route("read:self", s.handleRecommendations))
	mux.Handle("/api/v1/receipts", s.route("guard", s.handleReceipts))

	// 治理
	mux.Handle("/api/v1/policies", s.route("read:self", s.handlePolicies))
	mux.Handle("/api/v1/policies/", s.route("read:self", s.handlePolicyVersion))
	mux.Handle("/api/v1/policy", s.route("read:self", func(w http.ResponseWriter, r *http.Request, p Principal) {
		// 客户端 meter policy pull 的历史路径
		s.handlePolicies(w, r, p)
	}))
	mux.Handle("/api/v1/budgets", s.route("read:self", s.handleBudgets))
	mux.Handle("/api/v1/budgets/", s.route("read:self", s.handleBudget))
	mux.Handle("/api/v1/bundle", s.route("read:self", s.handleBundle))
	mux.Handle("/api/v1/policies/check", s.route("ingest", s.handlePolicyCheck))

	// 财务
	mux.Handle("/api/v1/closes", s.route("read:finance", s.handleCloses))
	mux.Handle("/api/v1/closes/", s.route("read:finance", s.handleClose))
	mux.Handle("/api/v1/invoices", s.route("read:finance", s.handleInvoices))
	mux.Handle("/api/v1/invoices/", s.route("read:finance", s.handleInvoice))
	mux.Handle("/api/v1/invoices/import/csv", s.route("write:finance", s.handleInvoiceCSV))
	mux.Handle("/api/v1/reconcile", s.route("read:finance", s.handleReconcile))
	mux.Handle("/api/v1/billing", s.route("read:finance", s.handleBilling))
	mux.Handle("/api/v1/costcenters", s.route("read:team", s.handleCostCenters))
	mux.Handle("/api/v1/costcenters/", s.route("admin", s.handleCostCenter))
	mux.Handle("/api/v1/pools", s.route("read:team", s.handlePools))
	mux.Handle("/api/v1/pools/", s.route("admin", s.handlePool))
	mux.Handle("/api/v1/allocation", s.route("read:team", s.handleAllocation))

	// 告警
	mux.Handle("/api/v1/alerts/rules", s.route("read:team", s.handleAlertRules))
	mux.Handle("/api/v1/alerts/channels", s.route("admin", s.handleAlertChannels))
	mux.Handle("/api/v1/alerts/events", s.route("read:team", s.handleAlertEvents))
	mux.Handle("/api/v1/alerts/evaluate", s.route("admin", s.handleAlertEvaluate))
	mux.Handle("/api/v1/alerts/test", s.route("admin", s.handleAlertTest))

	mux.Handle("/api/v1/audit", s.route("read:self", s.handleAudit))
	mux.Handle("/api/v1/plans", s.route("read:finance", s.handlePlans))

	// SCIM 2.0：目录同步用的 token 必须是管理员 token
	mux.Handle("/api/v1/scim/v2/Users", s.route("admin", s.handleSCIMUsers))
	mux.Handle("/api/v1/scim/v2/Users/", s.route("admin", s.handleSCIMUser))
	mux.Handle("/api/v1/scim/v2/Me", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fail(w, 404, "unsupported") }))

	// SSO
	mux.HandleFunc("/api/v1/sso/config", func(w http.ResponseWriter, r *http.Request) { s.ssoConfig(w, r) })
	mux.Handle("/api/v1/sso/authorize", s.anon(s.handleSSOAuthorize, 60))
	mux.Handle("/api/v1/sso/callback", s.anon(s.handleSSOCallback, 60))

	mux.Handle("/api/v1/meta", s.route("read:self", func(w http.ResponseWriter, r *http.Request, p Principal) {
		writeJSON(w, map[string]any{"version": Version, "pricingVersion": pricing.Version(), "serverTime": time.Now()})
	}))
	return mux
}

// ---------------- 配置 ----------------

func loadConfig(dir string) *Config {
	c := &Config{Listen: "127.0.0.1:8788", Version: Version}
	if data, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		if json.Unmarshal(data, c) != nil {
			// 配置损坏时不要用空配置覆盖它：保留现场，退回默认值。
			_ = os.Rename(filepath.Join(dir, "config.json"), filepath.Join(dir, "config.json.corrupt"))
			c = &Config{Listen: "127.0.0.1:8788", Version: Version}
		}
	}
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8788"
	}
	if c.Teams == nil {
		c.Teams = []Team{}
	}
	if c.Users == nil {
		c.Users = []User{}
	}
	return c
}

func (s *Server) saveConfig(c *Config) error {
	c.Version = Version
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(s.data, "config.json"), data, 0o600)
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) loadKeys() error {
	p := filepath.Join(s.data, "key.json")
	if data, err := os.ReadFile(p); err == nil {
		var k struct {
			Private string `json:"private"`
			Public  string `json:"public"`
		}
		if json.Unmarshal(data, &k) == nil {
			priv, e1 := base64.StdEncoding.DecodeString(k.Private)
			pub, e2 := base64.StdEncoding.DecodeString(k.Public)
			if e1 == nil && e2 == nil && len(priv) == ed25519.PrivateKeySize && len(pub) == ed25519.PublicKeySize {
				s.priv, s.pub = ed25519.PrivateKey(priv), ed25519.PublicKey(pub)
				return nil
			}
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	s.priv, s.pub = priv, pub
	data, _ := json.MarshalIndent(map[string]string{
		"private": base64.StdEncoding.EncodeToString(priv),
		"public":  base64.StdEncoding.EncodeToString(pub),
	}, "", "  ")
	return os.WriteFile(p, data, 0o600)
}

// ---------------- 通用辅助 ----------------

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func clientIP(r *http.Request) string {
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		return strings.TrimSpace(strings.Split(v, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return host
}

func ifEmptyStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

// fail 统一的 JSON 错误响应。
func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// decode 把请求体解析成 v，带了体积上限与 gzip 支持。
func (s *Server) decode(w http.ResponseWriter, r *http.Request, v any, max int64) bool {
	body, ok := readBody(w, r, max)
	if !ok {
		return false
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return true
	}
	if err := json.Unmarshal(body, v); err != nil {
		fail(w, 400, "JSON 解析失败: "+err.Error())
		return false
	}
	return true
}

func readBody(w http.ResponseWriter, r *http.Request, max int64) ([]byte, bool) {
	rd := io.Reader(r.Body)
	if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			fail(w, 400, "gzip 解压失败: "+err.Error())
			return nil, false
		}
		defer zr.Close()
		rd = zr
	}
	body, err := io.ReadAll(io.LimitReader(rd, max+1))
	if err != nil {
		fail(w, 400, err.Error())
		return nil, false
	}
	if int64(len(body)) > max {
		fail(w, 413, "请求体过大")
		return nil, false
	}
	return body, true
}

func pathID(r *http.Request, prefix string) string {
	return strings.TrimSpace(strings.TrimPrefix(r.URL.Path, prefix))
}

func (s *Server) now() time.Time { return time.Now().In(s.loc) }

// audit 记一条审计；actor 是 token ID 或 "anonymous"。
func (s *Server) audit(r *http.Request, p Principal, action, object, result string) {
	s.auditLog.append(Audit{
		Time: time.Now(), TeamID: p.TeamID, Actor: p.TokenID, ActorKind: p.Kind, Device: p.DeviceID,
		Action: action, Object: object, Result: result, IP: clientIP(r),
	})
}

func (s *Server) auditAnon(r *http.Request, teamID, action, object, result string) {
	s.auditLog.append(Audit{Time: time.Now(), TeamID: teamID, Actor: "anonymous", Action: action, Object: object, Result: result, IP: clientIP(r)})
}
