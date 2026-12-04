package cli

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/render"
)

func cmdStats(args []string) int {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	period := fs.String("period", "30d", "周期")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	var f filterSpec
	addFilterFlags(fs, &f)
	addIdentityFlag(fs, &f)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	from, to, label := analytics.RangeFor(*period, time.Now())
	ev := f.apply(FilterEvents(events, from, to))

	bySession := map[string][]model.Event{}
	for _, e := range ev {
		bySession[e.SessionID] = append(bySession[e.SessionID], e)
	}

	type stat struct {
		SessionID string         `json:"sessionId"`
		Edits     int            `json:"edits"`
		Retries   int            `json:"retries"`
		OneShot   float64        `json:"oneShotRate"`
		Category  map[string]int `json:"categories"`
	}
	stats := []stat{}
	totalEdits, totalRetries := 0, 0
	for sid, list := range bySession {
		sort.Slice(list, func(i, j int) bool { return list[i].Time.Before(list[j].Time) })
		lastFile := ""
		bashSince := false
		s := stat{SessionID: sid, Category: map[string]int{}}
		for _, e := range list {
			if e.Category != "" {
				s.Category[e.Category]++
			}
			isEdit := hasAny(e.Tools, "Edit", "Write", "MultiEdit", "NotebookEdit", "str_replace", "apply_patch")
			if isEdit && len(e.Files) > 0 {
				f := e.Files[0]
				if lastFile == f && bashSince {
					s.Retries++
				}
				s.Edits++
				lastFile = f
				bashSince = false
			}
			if len(e.Bash) > 0 {
				bashSince = true
			}
		}
		if s.Edits > 0 {
			s.OneShot = float64(s.Edits-s.Retries) / float64(s.Edits) * 100
			totalEdits += s.Edits
			totalRetries += s.Retries
			stats = append(stats, s)
		}
	}
	sort.Slice(stats, func(i, j int) bool { return stats[i].Edits > stats[j].Edits })

	overall := 0.0
	if totalEdits > 0 {
		overall = float64(totalEdits-totalRetries) / float64(totalEdits) * 100
	}
	cats := map[string]int{}
	for _, e := range ev {
		if e.Category != "" {
			cats[e.Category]++
		}
	}
	if *jsonOut {
		printJSON(map[string]any{"period": label, "oneShotRate": overall, "edits": totalEdits, "retries": totalRetries, "sessions": stats, "categories": cats})
		return 0
	}
	fmt.Printf("Stats · %s\n\n", label)
	fmt.Printf("编辑轮次  %d   重试  %d   one-shot %.1f%%\n\n", totalEdits, totalRetries, overall)
	if totalEdits == 0 {
		fmt.Println("没有可计算 one-shot 的编辑轮次。Claude Code 的 JSONL 会带工具与文件信息；其他工具可能没有。")
	}
	if len(stats) > 0 {
		rows := [][]string{}
		for i, s := range stats {
			if i >= 10 {
				break
			}
			rows = append(rows, []string{short(s.SessionID), fmt.Sprint(s.Edits), fmt.Sprint(s.Retries), fmt.Sprintf("%.0f%%", s.OneShot)})
		}
		render.Table(os.Stdout, []render.Column{{Name: "会话"}, {Name: "编辑", Align: 1}, {Name: "重试", Align: 1}, {Name: "one-shot", Align: 1}}, rows)
	}
	if len(cats) > 0 {
		fmt.Println("\n分类")
		type kv struct {
			k string
			v int
		}
		list := []kv{}
		for k, v := range cats {
			list = append(list, kv{k, v})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].v > list[j].v })
		parts := []string{}
		for _, x := range list {
			parts = append(parts, fmt.Sprintf("%s %d", x.k, x.v))
		}
		fmt.Println("  " + strings.Join(parts, " · "))
	}
	return 0
}

func hasAny(list []string, names ...string) bool {
	for _, x := range list {
		for _, n := range names {
			if strings.EqualFold(x, n) {
				return true
			}
		}
	}
	return false
}
