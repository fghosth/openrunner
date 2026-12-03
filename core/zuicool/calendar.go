package zuicool

// 空窗期把最酷当**赛历来源**用（票 06）。
//
// 平时最酷只是往田协赛历上「挂」报名信息的外挂。但田协每年 12 月中旬~次年 1 月
// 才公布次年目录（2026 目录是 2025-12-19 发的），那几周赛历脊柱是空的，
// 而最酷早就挂着次年比赛了 —— 2026-12-03 实测：田协 2027 = 0 场，最酷 2027 = 108 场。
//
// 把卡片直接收成赛历行，代价是田协那边白送的三件事得自己做：
//
//  1. **认项目**：田协有结构化的 raceItem，最酷只有标题，而标题里马拉松是裸写的
//     （「2027重庆马拉松」）。races.Categories 刻意不认裸「马拉松」（那边有
//     「迷你马拉松」「环岛马拉松31公里」），所以这里另写一份，并配一份黑名单。
//  2. **认省份**：地图按前端 GeoJSON 的省名**精确匹配**着色，最酷给的是简称「浙江」。
//  3. **认它到底是不是一场中国境内的公路赛**：最酷目录里越野/登山/徒步占大头，
//     还有境外赛（东京、柏林、芝加哥马拉松）和旅行社产品（「东京马拉松
//     4天3晚起点酒店套餐」）。放进只画中国的地图会既点不亮又污染省树计数。
//
// 三条都走「认不出就丢」，与 core/races 的 normalize 同一条口径：
// 少一场比赛比地图上多一个点不亮的假省份好。

import (
	"strings"

	"github.com/fghosth/openrunner/core/races"
)

// RaceIDPrefix 是最酷赛事在赛历里的主键前缀。
//
// 田协 raceId 是 10 位数字、最酷是 5 位，今天不撞，但两边共用 race_id 上的
// **唯一索引**，谁也不能保证以后不撞 —— 撞了就是整批写入失败。
const RaceIDPrefix = "zc:"

// Source 是这些行的来源标记，与 server 侧 store.RaceSourceZuicool 取值一致。
// 放在这里是 core 不许 import store 的妥协：改了必须两边一起改，测试会红。
const Source = "zuicool"

// RaceID 把最酷赛事 ID 变成赛历主键。
func RaceID(id string) string { return RaceIDPrefix + id }

// titleExcludes 是「标题带距离词但不是公路马拉松」的黑名单，每条都有实测出处：
//
//	垂直   连云港苏宁广场垂直马拉松（爬楼赛）
//	套餐   2027东京马拉松（浙江中旅4天3晚起点酒店套餐）—— 旅行社产品，不是比赛
//	越野/登山/登高/徒步/跑山/山径/山野/冰雪/少儿/定向   最酷目录里占大头
//	迷你   迷你马拉松（田协那边同款陷阱）
//	线上   线上赛的比赛日是活动截止日，画到地图上会指向不存在的位置
//	训练赛 FUGA 训练赛之类，不是可报名的正赛
var titleExcludes = []string{
	"垂直", "套餐", "越野", "登山", "登高", "徒步", "跑山", "山径", "山野",
	"冰雪", "少儿", "定向", "迷你", "线上", "训练赛",
}

var (
	halfNeedles = []string{"半程", "半马", "21.0975", "21公里", "21km"}
	fullNeedles = []string{"马拉松", "全程", "全马", "42.195", "42公里", "42km"}
	tenNeedles  = []string{"10公里", "十公里", "10km", "10.0公里"}
)

func containsAny(lowered string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(lowered, strings.ToLower(n)) {
			return true
		}
	}
	return false
}

// TitleCategories 从最酷标题认项目，返回顺序与 races.AllCategories 一致。
// 认不出项目或命中黑名单时返回 nil，调用方据此把这条踢出赛历。
func TitleCategories(title string) []races.Category {
	t := strings.ToLower(title)
	if containsAny(t, titleExcludes) {
		return nil
	}
	// 半程优先：「半程马拉松」里也含「马拉松」，不能两边都记。
	half := containsAny(t, halfNeedles)
	full := !half && containsAny(t, fullNeedles)
	ten := containsAny(t, tenNeedles)

	var out []races.Category
	if full {
		out = append(out, races.CategoryFull)
	}
	if half {
		out = append(out, races.CategoryHalf)
	}
	if ten {
		out = append(out, races.CategoryTen)
	}
	return out
}

// provinceFull 把最酷的省名简称补成前端 GeoJSON 用的全名。
//
// 全名必须与 web/src/assets/china-provinces.json 的 properties.name **逐字一致**，
// 差一个字那块地就点不亮（store.RaceEventModel.Province 上写的就是这条）。
var provinceFull = map[string]string{
	"北京": "北京市", "天津": "天津市", "上海": "上海市", "重庆": "重庆市",
	"河北": "河北省", "山西": "山西省", "辽宁": "辽宁省", "吉林": "吉林省",
	"黑龙江": "黑龙江省", "江苏": "江苏省", "浙江": "浙江省", "安徽": "安徽省",
	"福建": "福建省", "江西": "江西省", "山东": "山东省", "河南": "河南省",
	"湖北": "湖北省", "湖南": "湖南省", "广东": "广东省", "海南": "海南省",
	"四川": "四川省", "贵州": "贵州省", "云南": "云南省", "陕西": "陕西省",
	"甘肃": "甘肃省", "青海": "青海省", "台湾": "台湾省",
	"内蒙古": "内蒙古自治区", "广西": "广西壮族自治区", "西藏": "西藏自治区",
	"宁夏": "宁夏回族自治区", "新疆": "新疆维吾尔自治区",
	"香港": "香港特别行政区", "澳门": "澳门特别行政区",
	// 最酷对境外赛把国家写在第一段，港澳则写成「中国香港」
	"中国香港": "香港特别行政区", "中国澳门": "澳门特别行政区", "中国台湾": "台湾省",
}

// provinceIsFull 认已经带全后缀的原文（少数卡片直接给「浙江省」）。
var provinceIsFull = func() map[string]bool {
	m := make(map[string]bool, len(provinceFull))
	for _, v := range provinceFull {
		m[v] = true
	}
	return m
}()

var municipalities = map[string]bool{"北京市": true, "天津市": true, "上海市": true, "重庆市": true}

// ProvinceName 把最酷地址第一段的简称补成 GeoJSON 全名。
// 认不出一律 false —— 境外赛（日本/德国/美国…）不收，见包注释第 3 条。
func ProvinceName(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if full, ok := provinceFull[s]; ok {
		return full, true
	}
	if provinceIsFull[s] {
		return s, true
	}
	return "", false
}

func hasAnySuffix(s string, suffixes ...string) bool {
	for _, x := range suffixes {
		if strings.HasSuffix(s, x) {
			return true
		}
	}
	return false
}

// SplitAddress 把卡片上的「浙江 宁波市 余姚市 陆埠镇…」切成省/市/区。
//
// 两个坑：
//   - 直辖市给的是「北京 朝阳区 …」，市下面直接是区。按田协的口径补成
//     北京市/北京市/朝阳区，否则市一级榜单上同一个市会有两种写法。
//   - 第三段不总是区，可能是自由文本（「广东 茂名市 中国第一滩景区」）。
//     所以只认**短**的 区/县/市/旗 结尾，长的那律当详细地址丢掉，
//     不然省树里会冒出一堆「中国第一滩景区」这种假区。
func SplitAddress(addr string) (province, city, district string, ok bool) {
	fields := strings.Fields(addr)
	if len(fields) == 0 {
		return "", "", "", false
	}
	p, ok := ProvinceName(fields[0])
	if !ok {
		return "", "", "", false
	}
	rest := fields[1:]
	short := func(s string, max int, suffixes ...string) bool {
		return hasAnySuffix(s, suffixes...) && len([]rune(s)) <= max
	}
	switch {
	case municipalities[p]:
		city = p
		if len(rest) > 0 && short(rest[0], 6, "区", "县", "市") {
			district = rest[0]
		}
	case hasAnySuffix(p, "特别行政区", "台湾省"):
		// 卡片这里直接给「九龍尖沙咀弥敦道」这种自由文本，没有市/区可用
	default:
		if len(rest) > 0 && short(rest[0], 12, "市", "州", "盟", "地区") {
			city = rest[0]
		}
		if len(rest) > 1 && short(rest[1], 6, "区", "县", "旗") {
			district = rest[1]
		} else if len(rest) > 1 && short(rest[1], 5, "市") {
			// 县级市：余姚市、江阴市、泸水市
			district = rest[1]
		}
	}
	return p, city, district, true
}

// CalendarRace 是一条来自最酷的赛历行。字段与 store.RaceEventModel 对齐，
// 但 core 不碰数据库，所以自己有一份（server 侧负责搬运）。
type CalendarRace struct {
	ID         string // 带 RaceIDPrefix 的赛历主键
	Name       string
	Date       string // YYYY-MM-DD
	Province   string // GeoJSON 全名
	City       string
	District   string
	Categories []races.Category
}

// ToCalendar 把一张卡片变成赛历行。返回 false 的每一种都是「宁缺毋假」：
// 认不出项目、认不出中国境内的省份、或者没有比赛日。
func ToCalendar(e ListEntry) (CalendarRace, bool) {
	if e.ID == "" || e.Date == "" {
		return CalendarRace{}, false
	}
	cats := TitleCategories(e.Title)
	if len(cats) == 0 {
		return CalendarRace{}, false
	}
	prov, city, dist, ok := SplitAddress(e.Address)
	if !ok {
		return CalendarRace{}, false
	}
	return CalendarRace{
		ID:         RaceID(e.ID),
		Name:       e.Title,
		Date:       e.Date,
		Province:   prov,
		City:       city,
		District:   dist,
		Categories: cats,
	}, true
}
