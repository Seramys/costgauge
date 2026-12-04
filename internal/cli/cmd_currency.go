package cli

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/currency"
	"github.com/meter-dev/meter/internal/render"
)

// cmdCurrency 管理展示币种：USD 记账，展示时换算。
func cmdCurrency(args []string) int {
	fs := flag.NewFlagSet("currency", flag.ContinueOnError)
	list := fs.Bool("list", false, "列出支持的币种")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	rate := fs.Float64("rate", 0, "手动指定汇率（1 USD = 多少目标币种），离线或内定汇率时用")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *list || (fs.NArg() == 0 && *rate == 0) {
		if *jsonOut {
			printJSON(map[string]any{"active": currency.Current(), "codes": currency.Codes()})
			return 0
		}
		cur := currency.Current()
		fmt.Printf("当前展示币种 %s（1 USD = %.4f %s）%s\n\n", cur.Code, cur.Rate, cur.Code, noteSuffix(cur.Note))
		rows := [][]string{}
		codes := currency.Codes()
		sort.Strings(codes)
		for _, c := range codes {
			mark := ""
			if c == cur.Code {
				mark = "●"
			}
			rows = append(rows, []string{mark, c, currency.Symbol(c), fmt.Sprint(currency.Digits(c))})
		}
		render.Table(os.Stdout, []render.Column{{Name: ""}, {Name: "代码"}, {Name: "符号"}, {Name: "小数位", Align: 1}}, rows)
		fmt.Printf("\n用法: meter currency <CODE>   ·   meter currency --rate 7.2 CNY\n")
		return 0
	}

	code := strings.Join(fs.Args(), "")
	if code == "" {
		fmt.Fprintln(os.Stderr, "用法: meter currency <CODE> [--rate 7.2]")
		return 2
	}

	var st currency.State
	var err error
	if *rate > 0 {
		st, err = currency.SetRate(code, *rate)
	} else {
		st, err = currency.Set(code)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	cfg.Currency = st.Code
	if err := cfg.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if *jsonOut {
		printJSON(st)
		return 0
	}
	fmt.Printf("已切换到 %s（1 USD = %.4f %s）%s\n", st.Code, st.Rate, st.Code, noteSuffix(st.Note))
	return 0
}

func noteSuffix(note string) string {
	if note == "" {
		return ""
	}
	return " · " + note
}
