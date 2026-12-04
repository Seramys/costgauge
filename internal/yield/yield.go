// Package yield 把 AI 花费和 git 产出对齐：按时间窗口把每个提交归给至多一条会话，
// 再把会话分成 productive / reverted / abandoned / ambiguous 四类。
//
// 归因方法是启发式的（timestamp-window）：提交落在哪条会话的 [start, end] 里就归谁，
// 多条会话同时覆盖时归给窗口更紧的那条。这和 codeburn 的口径一致，
// 报告里会显式标注 methodology，避免被当成精确归因。
package yield

import (
	"bufio"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

// Category 是会话的产出分类。
type Category string

const (
	Productive Category = "productive"
	Reverted   Category = "reverted"
	Abandoned  Category = "abandoned"
	Ambiguous  Category = "ambiguous"
)

// Methodology 是归因方法标识，写进报告便于核对。
const Methodology = "timestamp-window"

// Commit 是一次 git 提交的最小信息。
type Commit struct {
	Hash    string    `json:"hash"`
	Tree    string    `json:"tree"`
	Time    time.Time `json:"time"`
	Subject string    `json:"subject"`
	Refs    string    `json:"refs,omitempty"`
	// Body 是提交正文。git 的标准 revert 把被撤销的 hash 写在正文里
	// （This reverts commit <hash>），只看标题会漏判。
	Body   string `json:"body,omitempty"`
	InMain bool   `json:"inMain"`
	Revert bool   `json:"isRevert"`
}

// Session 是一条待归因的会话。
type Session struct {
	ID      string    `json:"sessionId"`
	Project string    `json:"project"`
	CWD     string    `json:"cwd"`
	Tool    string    `json:"tool"`
	Branch  string    `json:"gitBranch,omitempty"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	CostUSD float64   `json:"costUsd"`
	// Sidechain 会话不参与归因（subagent 不代表独立交付）。
	Sidechain bool `json:"isSidechain,omitempty"`
}

// Result 是一条会话的归因结果。
type Result struct {
	Session  Session  `json:"session"`
	Category Category `json:"category"`
	// Commits 是归到这条会话的提交短 hash。
	Commits []string `json:"commits,omitempty"`
	// Method 说明判定依据：timestamp-window | squash-merge | none。
	Method string `json:"method"`
	// RevertedCommits 是后来被 revert 的提交。
	RevertedCommits []string `json:"revertedCommits,omitempty"`
}

// Totals 是四类分类的金额合计。
type Totals struct {
	Sessions int     `json:"sessions"`
	CostUSD  float64 `json:"costUsd"`
	Commits  int     `json:"commits"`
}

// Report 是一次 yield 分析的结果。
type Report struct {
	Period      string              `json:"period"`
	Methodology string              `json:"methodology"`
	Results     []Result            `json:"sessions"`
	Totals      map[Category]Totals `json:"totals"`
	Repos       []string            `json:"repos"`
	Notes       []string            `json:"notes,omitempty"`
}

// SessionsFromEvents 把事件聚合成会话窗口。
func SessionsFromEvents(events []model.Event) []Session {
	byID := map[string]*Session{}
	order := []string{}
	for _, e := range events {
		if e.SessionID == "" {
			continue
		}
		s, ok := byID[e.SessionID]
		if !ok {
			s = &Session{ID: e.SessionID, Project: e.Project, CWD: e.CWD, Tool: e.Tool, Start: e.Time, End: e.Time}
			byID[e.SessionID] = s
			order = append(order, e.SessionID)
		}
		s.CostUSD += e.CostUSD
		if e.Time.Before(s.Start) {
			s.Start = e.Time
		}
		if e.Time.After(s.End) {
			s.End = e.Time
		}
		if s.CWD == "" && e.CWD != "" {
			s.CWD = e.CWD
		}
		if s.Branch == "" && e.GitBranch != "" {
			s.Branch = e.GitBranch
		}
		if e.IsSidechain {
			s.Sidechain = true
		}
	}
	out := make([]Session, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out
}

// LoadRepo 读取一个 git 仓库的提交。since/until 限定时间窗，避免扫全历史。
func LoadRepo(dir string, since, until time.Time) ([]Commit, error) {
	args := []string{"-C", dir, "log", "--all", "--no-color",
		"--pretty=format:%H%x1f%T%x1f%cI%x1f%s%x1f%D%x1f%b%x1e",
		"--max-count=3000"}
	if !since.IsZero() {
		args = append(args, "--since="+since.Add(-24*time.Hour).Format(time.RFC3339))
	}
	if !until.IsZero() {
		args = append(args, "--until="+until.Add(24*time.Hour).Format(time.RFC3339))
	}
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return nil, err
	}
	commits := []Commit{}
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		parts := strings.Split(sc.Text(), "\x1f")
		if len(parts) < 4 {
			continue
		}
		t, err := time.Parse(time.RFC3339, parts[2])
		if err != nil {
			continue
		}
		refs := ""
		if len(parts) > 4 {
			refs = parts[4]
		}
		commits = append(commits, Commit{
			Hash: parts[0], Tree: parts[1], Time: t, Subject: parts[3], Refs: refs,
			Revert: isRevertSubject(parts[3]),
		})
	}
	return commits, nil
}

// mainCommits 返回默认主分支可达的提交集合。
func mainCommits(dir string) map[string]bool {
	set := map[string]bool{}
	for _, ref := range mainRefs(dir) {
		out, err := exec.Command("git", "-C", dir, "rev-list", ref, "--max-count=20000").Output()
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				set[line] = true
			}
		}
		if len(set) > 0 {
			return set
		}
	}
	return set
}

func mainRefs(dir string) []string {
	refs := []string{}
	if out, err := exec.Command("git", "-C", dir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD").Output(); err == nil {
		refs = append(refs, strings.TrimSpace(string(out)))
	}
	for _, candidate := range []string{"origin/main", "main", "origin/master", "master"} {
		if exec.Command("git", "-C", dir, "rev-parse", "--verify", "--quiet", candidate).Run() == nil {
			refs = append(refs, candidate)
		}
	}
	return refs
}

// branchTips 返回分支名 → 分支上独有的提交（用于 squash-merge 救援）。
func branchTips(dir string) map[string][]Commit {
	out := map[string][]Commit{}
	raw, err := exec.Command("git", "-C", dir, "for-each-ref",
		"--format=%(refname:short)%x1f%(objectname)", "refs/heads").Output()
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		parts := strings.Split(strings.TrimSpace(line), "\x1f")
		if len(parts) != 2 || parts[0] == "" {
			continue
		}
		list, err := exec.Command("git", "-C", dir, "log", parts[0], "--not",
			"origin/main", "main", "origin/master", "master",
			"--pretty=format:%H%x1f%T%x1f%cI%x1f%s", "--max-count=200").Output()
		if err != nil {
			continue
		}
		commits := []Commit{}
		for _, l := range strings.Split(string(list), "\n") {
			f := strings.Split(strings.TrimSpace(l), "\x1f")
			if len(f) < 4 {
				continue
			}
			t, err := time.Parse(time.RFC3339, f[2])
			if err != nil {
				continue
			}
			commits = append(commits, Commit{Hash: f[0], Tree: f[1], Time: t, Subject: f[3]})
		}
		if len(commits) > 0 {
			out[parts[0]] = commits
		}
	}
	return out
}

func isRevertSubject(s string) bool {
	l := strings.ToLower(s)
	return strings.HasPrefix(l, "revert") || strings.Contains(l, "this reverts commit")
}

// Attribute 对一批会话做归因。dirs 是涉及的仓库目录。
func Attribute(sessions []Session, repos map[string][]Commit) Report {
	rep := Report{Methodology: Methodology, Results: []Result{}, Totals: map[Category]Totals{}}
	repoDirs := make([]string, 0, len(repos))
	for d := range repos {
		repoDirs = append(repoDirs, d)
	}
	sort.Strings(repoDirs)
	rep.Repos = repoDirs

	// 每条会话只在其 cwd 对应的仓库里参与归因。
	byRepo := map[string][]Session{}
	for _, s := range sessions {
		if s.Sidechain || s.CWD == "" {
			continue
		}
		byRepo[s.CWD] = append(byRepo[s.CWD], s)
	}

	for dir, list := range byRepo {
		commits := repos[dir]
		if len(commits) == 0 {
			for _, s := range list {
				rep.Results = append(rep.Results, Result{Session: s, Category: Abandoned, Method: "none"})
			}
			continue
		}
		// 提交 → 会话：取窗口最紧的那条。
		owner := map[string]int{}
		for _, c := range commits {
			best := -1
			bestSpan := time.Duration(1<<62 - 1)
			for i, s := range list {
				if c.Time.Before(s.Start) || c.Time.After(s.End) {
					continue
				}
				span := s.End.Sub(s.Start)
				if span < bestSpan || (span == bestSpan && best >= 0 && list[i].ID < list[best].ID) {
					best, bestSpan = i, span
				}
			}
			if best >= 0 {
				owner[c.Hash] = best
			}
		}

		rescue := squashRescue(dir, commits, list)

		for i, s := range list {
			r := Result{Session: s, Method: "timestamp-window"}
			reverted := 0
			for _, c := range commits {
				if owner[c.Hash] != i {
					continue
				}
				short := shortHash(c.Hash)
				if c.Revert {
					continue // revert 提交本身不算产出
				}
				r.Commits = append(r.Commits, short)
				if c.RevertOf(commits) {
					reverted++
					r.RevertedCommits = append(r.RevertedCommits, short)
				}
			}
			rescuedHash, rescued := rescue[i]
			switch {
			case len(r.Commits) > 0 && reverted == len(r.Commits):
				r.Category = Reverted
			case len(r.Commits) > 0:
				r.Category = Productive
			case rescued:
				r.Category = Productive
				r.Method = "squash-merge"
				if rescuedHash != "" {
					r.Commits = []string{rescuedHash}
				}
			case overlapped(list, i, owner):
				r.Category = Ambiguous
			default:
				r.Category = Abandoned
				r.Method = "none"
			}
			rep.Results = append(rep.Results, r)
		}
	}

	sort.Slice(rep.Results, func(i, j int) bool {
		return rep.Results[i].Session.CostUSD > rep.Results[j].Session.CostUSD
	})
	for _, r := range rep.Results {
		t := rep.Totals[r.Category]
		t.Sessions++
		t.CostUSD += r.Session.CostUSD
		t.Commits += len(r.Commits)
		rep.Totals[r.Category] = t
	}
	return rep
}

// RevertOf 判断该提交是否被后续的 revert 提交撤销。
func (c Commit) RevertOf(all []Commit) bool {
	short := shortHash(c.Hash)
	for _, other := range all {
		if !other.Revert || !other.Time.After(c.Time) {
			continue
		}
		// 标准 revert 的正文写全 hash；手工写的标题可能只写短 hash。
		if strings.Contains(other.Body, c.Hash) || strings.Contains(other.Body, short) ||
			strings.Contains(other.Subject, c.Hash) || strings.Contains(other.Subject, short) {
			return true
		}
	}
	return false
}

// squashRescue 实现 squash-merge 救援：分支 tip 的 tree 与 main 上某个提交的 tree 相同，
// 且该分支上至少有一个提交落在会话窗口内。
func squashRescue(dir string, commits []Commit, list []Session) map[int]string {
	out := map[int]string{}
	branches := branchTips(dir)
	if len(branches) == 0 {
		return out
	}
	mainTree := map[string]string{}
	for _, c := range commits {
		if c.InMain {
			mainTree[c.Tree] = c.Hash
		}
	}
	// 没有 InMain 标记时，退化为「tree 出现在提交列表里」。
	if len(mainTree) == 0 {
		for _, c := range commits {
			mainTree[c.Tree] = c.Hash
		}
	}
	for i, s := range list {
		if s.Branch == "" {
			continue
		}
		branchCommits, ok := branches[s.Branch]
		if !ok {
			continue
		}
		inside := false
		for _, bc := range branchCommits {
			if !bc.Time.Before(s.Start) && !bc.Time.After(s.End) {
				inside = true
				break
			}
		}
		if !inside {
			continue
		}
		tip := branchCommits[0]
		if h, ok := mainTree[tip.Tree]; ok {
			out[i] = shortHash(h)
		}
	}
	return out
}

// overlapped 判断这条会话的窗口是否与另一条会话重叠，且提交被对方拿走。
func overlapped(list []Session, idx int, owner map[string]int) bool {
	s := list[idx]
	took := false
	for _, o := range owner {
		if o == idx {
			return false
		}
		if o >= 0 {
			took = true
		}
	}
	if !took {
		return false
	}
	for j, other := range list {
		if j == idx {
			continue
		}
		if s.Start.Before(other.End) && other.Start.Before(s.End) {
			return true
		}
	}
	return false
}

func shortHash(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

// MarkInMain 给提交打上「已在主分支」标记。
func MarkInMain(dir string, commits []Commit) []Commit {
	set := mainCommits(dir)
	if len(set) == 0 {
		return commits
	}
	for i := range commits {
		commits[i].InMain = set[commits[i].Hash]
	}
	return commits
}
