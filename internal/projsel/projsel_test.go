package projsel

import "testing"

func TestSubstringMatch(t *testing.T) {
	cases := []struct {
		project, cwd, spec string
		want               bool
	}{
		{"Atlas 支付重构", "", "atlas", true},
		{"Atlas 支付重构", "", "ATLAS", true},
		{"Helios 数据平台", "", "nova", false},
		{"", "/home/me/work/nova", "nova", true},
		{"", "/home/me/work/nova", "helio", false},
		{"", "", "", true},
	}
	for _, c := range cases {
		if got := Match(c.project, c.cwd, c.spec); got != c.want {
			t.Errorf("Match(%q,%q,%q)=%v want %v", c.project, c.cwd, c.spec, got, c.want)
		}
	}
}

func TestAbsolutePathMatchesOnlyInside(t *testing.T) {
	// 绝对路径只选该目录及其内部，不误伤同名前缀的兄弟目录。
	if !Match("", "/work/nova/app", "/work/nova") {
		t.Fatal("子目录应命中")
	}
	if !Match("", "/work/nova", "/work/nova") {
		t.Fatal("本身应命中")
	}
	if Match("", "/work/nova-2/app", "/work/nova") {
		t.Fatal("同名前缀的兄弟目录不应命中")
	}
	if Match("", "/work/other", "/work/nova") {
		t.Fatal("无关目录不应命中")
	}
}

func TestAbsolutePathFallsBackToBasename(t *testing.T) {
	// 事件没有 cwd 时，项目名等于 basename 也算命中。
	if !Match("nova", "", "/work/nova") {
		t.Fatal("项目名等于 basename 应命中")
	}
}

func TestMatchAnyUnion(t *testing.T) {
	if !MatchAny("Atlas", "", []string{"nova", "atlas"}) {
		t.Fatal("任一命中即为真")
	}
	if MatchAny("Helios", "", []string{"nova", "atlas"}) {
		t.Fatal("都不命中应为假")
	}
}

func TestIsAbsolute(t *testing.T) {
	for _, s := range []string{"/work/nova", `C:\work\nova`, `\\server\share`, "D:/x"} {
		if !IsAbsolute(s) {
			t.Errorf("%q 应为绝对路径", s)
		}
	}
	for _, s := range []string{"nova", "work/nova", ""} {
		if IsAbsolute(s) {
			t.Errorf("%q 不应为绝对路径", s)
		}
	}
}
