package zuicool

import (
	"strings"
	"testing"

	"github.com/fghosth/openrunner/core/races"
)

// 空窗期把最酷当赛历来源用（票 06）的三条归一：认项目、认省份、认它是不是
// 一场中国境内的公路赛。标题全部来自 2026-12-03 的真实最酷目录，
// 不是编的 —— 编的话就只会测到自己已经想到的坑。

func TestTitleCategories(t *testing.T) {
	cases := []struct {
		title string
		want  string // 逗号分隔，与 races.JoinCategories 同形；空串 = 不收
	}{
		// 裸「马拉松」在田协那边是禁词，在这里必须是全马，否则次年一场全马都收不到
		{"2027重庆马拉松", "full"},
		{"2027建发厦门马拉松赛", "full"},
		{"2027人民保险茂名马拉松赛", "full"},
		{"2027渣打香港马拉松", "full"},
		{"2027万和顺德容桂马拉松", "full"},
		// 半程优先：「半程马拉松」里也含「马拉松」，不能两个都记
		{"2027眉山仁寿半程马拉松暨跑遍四川（眉山站）", "half"},
		{"2027粤港澳大湾区女子半程马拉松", "half"},
		{"2027上海嘉定半程马拉松暨蒸蒸日上迎新跑", "half"},
		{"2027中缅瑞丽—木姐跨国半程马拉松", "half"},
		// 10 公里：上游大小写混着写
		{"2027中国田径协会10公里精英赛（怒江·泸水）", "10k"},
		{"WSE 10KM OPEN 桂林站", "10k"},
		{"2027国缘杯枣庄10公里迎新悦跑", "10k"},
		// 以下每一条都是真实存在、且**不该**进马拉松赛历的
		{"2027连云港第六届苏宁广场垂直马拉松", ""},       // 爬楼赛
		{"2027东京马拉松（浙江中旅4天3晚起点酒店套餐）", ""}, // 旅行社产品
		{"2027黄山徽州古城百公里越野赛", ""},
		{"2027余姚四明山登山系列赛（陆埠站）暨第八届迎新登高大会", ""},
		{"2027有风·深汕合作区鲘门百安半岛山海徒步赛", ""},
		{"2027江阴暨阳花山新年越野跑", ""},
		{"2027探山越野虞山少儿山径赛", ""},
		{"2027FUGA训练赛·北京香山迎新跑", ""},
		{"锐进四季—2027第三届元旦亲子迎新跑", ""},
		{"2027第十届长春冰马嘉年华", ""},
		{"无锡走马观湖马山行", ""},
	}
	for _, c := range cases {
		got := races.JoinCategories(TitleCategories(c.title))
		if got != c.want {
			t.Errorf("%q\n  got %q want %q", c.title, got, c.want)
		}
	}
}

func TestProvinceName(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"浙江", "浙江省"},
		{"广东", "广东省"},
		{"广西", "广西壮族自治区"},
		{"内蒙古", "内蒙古自治区"},
		{"新疆", "新疆维吾尔自治区"},
		{"北京", "北京市"},
		{"中国香港", "香港特别行政区"},
		{"浙江省", "浙江省"}, // 已经给全名的也认
	}
	for _, c := range cases {
		got, ok := ProvinceName(c.raw)
		if !ok || got != c.want {
			t.Errorf("ProvinceName(%q) = %q,%v，应为 %q", c.raw, got, ok, c.want)
		}
	}
	// 认不出的一律拒：最酷目录里境外赛把国家写在第一段，
	// 放进只画中国的地图既点不亮又污染省树计数。
	for _, bad := range []string{"日本", "德国", "美国", "沙特阿拉伯", "", "   "} {
		if got, ok := ProvinceName(bad); ok {
			t.Errorf("ProvinceName(%q) 不该认，实际给了 %q", bad, got)
		}
	}
}

func TestSplitAddress(t *testing.T) {
	cases := []struct {
		addr             string
		prov, city, dist string
		ok               bool
	}{
		{"浙江 宁波市 余姚市 陆埠镇阳明温泉山庄", "浙江省", "宁波市", "余姚市", true},
		{"广东 广州市 天河区 广汕一路500号 广东成至飞行学院", "广东省", "广州市", "天河区", true},
		{"广西 桂林市 秀峰区 张家村傩文化展示馆", "广西壮族自治区", "桂林市", "秀峰区", true},
		// 直辖市：市下面直接是区，按田协口径把市补成同名
		{"北京 朝阳区 北京奥林匹克森林公园北园西门广场", "北京市", "北京市", "朝阳区", true},
		{"天津 西青区 天津水西公园南门内广场", "天津市", "天津市", "西青区", true},
		// 第三段是自由文本，不能当区（否则省树里会冒出「中国第一滩景区」这种假区）
		{"广东 茂名市 中国第一滩景区", "广东省", "茂名市", "", true},
		// 自治州名字很长，不能被长度上限误杀
		{"云南 德宏傣族景颇族自治州 瑞丽市 某地", "云南省", "德宏傣族景颇族自治州", "瑞丽市", true},
		// 特别行政区没有市/区可用
		{"中国香港 九龍尖沙咀弥敦道", "香港特别行政区", "", "", true},
		// 境外与空地址
		{"日本 东京 东京都厅（市政大楼）", "", "", "", false},
		{"", "", "", "", false},
	}
	for _, c := range cases {
		p, city, dist, ok := SplitAddress(c.addr)
		if ok != c.ok || p != c.prov || city != c.city || dist != c.dist {
			t.Errorf("SplitAddress(%q)\n  got %q/%q/%q ok=%v\n want %q/%q/%q ok=%v",
				c.addr, p, city, dist, ok, c.prov, c.city, c.dist, c.ok)
		}
	}
}

// 真实 fixture 上的端到端归一：三张卡片里只有一张该进赛历。
func TestToCalendar_realFixture(t *testing.T) {
	entries := ParseList(fixture(t, "list_newreg.html"))
	if len(entries) != 3 {
		t.Fatalf("fixture 应有 3 张卡片，实际 %d", len(entries))
	}
	var got []string
	for _, e := range entries {
		cr, ok := ToCalendar(e)
		if !ok {
			continue
		}
		got = append(got, strings.Join([]string{cr.ID, cr.Date, cr.Province, cr.City, cr.District,
			races.JoinCategories(cr.Categories)}, "|"))
	}
	want := []string{"zc:35270|2027-03-14|广西壮族自治区|桂林市|秀峰区|10k"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("赛历行不对\n got %v\nwant %v", got, want)
	}
	// 地址解析必须真的跑起来，否则 ToCalendar 会「全都认不出省份」而静默空掉
	if entries[0].Address == "" {
		t.Error("ParseList 没解析出地址，空窗补位会一条都收不进来")
	}
}

func TestRaceID(t *testing.T) {
	if got := RaceID("13255"); got != "zc:13255" {
		t.Errorf("RaceID = %q", got)
	}
	// 前缀是硬要求：田协 raceId 是 10 位数字，最酷是 5 位，
	// 但两边共用 race_id 的唯一索引，不能赌它们永远不撞。
	if !strings.HasPrefix(RaceID("1000284161"), RaceIDPrefix) {
		t.Error("赛历主键必须带来源前缀")
	}
}
