package bot

import "testing"

// 命令解析：中文/英文、空格/连写金额、任意 @机器人后缀（群命令菜单点选会自动带上）。
func TestSplitCommand(t *testing.T) {
	// 群里从命令菜单点选时，Telegram 自动追加机器人用户名后缀
	const bot = "@LGD_Jingcai_bot"
	cases := []struct {
		text    string
		wantCmd string
		wantArg string // 第一个参数
	}{
		// 基础形式
		{"/market", "market", ""},
		{"/up 100", "up", "100"},
		{"/押涨 100", "押涨", "100"},
		{"/up100", "up", "100"}, // 英文连写
		{"/押涨100", "押涨", "100"}, // 中文连写
		{"/上积分 @user 500", "上积分", "@user"},
		{"/余额", "余额", ""},
		// 带 @机器人后缀（菜单点选形式）——任意用户名都要能剥掉
		{"/market" + bot, "market", ""},
		{"/help" + bot, "help", ""},
		{"/up" + bot + " 100", "up", "100"},
		{"/up100" + bot, "up", "100"}, // 连写 + 后缀组合
		{"/押涨100" + bot, "押涨", "100"},
		{"/押涨" + bot + " 100", "押涨", "100"},
		{"/start" + bot, "start", ""},
		{"/odds", "odds", ""},
		{"/盘口价" + bot, "盘口价", ""},
	}
	for _, c := range cases {
		cmd, args := splitCommand(c.text)
		arg := ""
		if len(args) > 0 {
			arg = args[0]
		}
		if cmd != c.wantCmd || arg != c.wantArg {
			t.Errorf("splitCommand(%q) = (%q, %q), want (%q, %q)",
				c.text, cmd, arg, c.wantCmd, c.wantArg)
		}
	}
}

func TestNumberFormat(t *testing.T) {
	ints := map[int64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -12345: "-12,345"}
	for n, want := range ints {
		if got := fmtInt(n); got != want {
			t.Errorf("fmtInt(%d) = %q, want %q", n, got, want)
		}
	}
	usd := map[float64]string{59471.74: "59,471.74", 0.5: "0.50", 999.999: "1,000.00", -12.3: "-12.30"}
	for p, want := range usd {
		if got := fmtUSD(p); got != want {
			t.Errorf("fmtUSD(%v) = %q, want %q", p, got, want)
		}
	}
}
