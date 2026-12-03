package zuicool

// 赛事名 → 田协认证级别的映射（票 07：空窗补位进来的最酷场次没有级别）。
//
// 为什么可以这么推：田协的 A/B/C 认证**逐年基本不变**，而次年目录要到 12 月中旬~
// 次年 1 月才公布，那几周次年那场在赛历里根本不存在，只能拿往年记录里的级别来推。
// 上游就是我们已经在抓赛历的那个接口（`raceGrade` 字段），不用再去爬
// athletics.org.cn 的年度目录通知 —— 那玩意儿一年一套版式，正是要避免的维护负担。
//
// 匹配口径与 match.go 同源（Normalize + similarity），因为要解决的是同一个问题：
// 两边的名字不是一套口径，最酷带赞助商前缀（「2027人民保险茂名马拉松赛」对
// 「2025茂名马拉松赛」）。但**这里错配的代价比报名截止错配小**（一个徽章 vs
// 一个截止日期 + 一条报名链接），所以允许模糊命中 —— 代价是必须再加一道城市校验。

import "sort"

// GradeRow 是一条「某年某赛的田协级别」记录，来自赛历接口的 raceGrade。
type GradeRow struct {
	Name  string
	Grade string
	City  string
	Year  int
}

// gradeEntry 是索引里的一条，Key 是归一后的名字。
type gradeEntry struct {
	key   string
	grade string
	city  string
	year  int
	name  string
}

// gradeMinRatio 是模糊命中的下限。与 matchMinRatio 同值，但**门槛低一档也能接受**：
// 这里错了只是一个徽章不准，报名匹配错了会把人送去别的比赛。
const gradeMinRatio = 0.75

// GradeIndex 按归一名查田协级别。
type GradeIndex struct {
	entries []gradeEntry
	exact   map[string]gradeEntry
}

// NewGradeIndex 建索引。同一个归一名出现多次时留**最近一年**的级别 ——
// 级别会调（A↔B），往年的记录只是兜底，近的那份更可信。
func NewGradeIndex(rows []GradeRow) *GradeIndex {
	byKey := make(map[string]gradeEntry, len(rows))
	for _, r := range rows {
		if r.Grade == "" || r.Name == "" {
			continue
		}
		k := Normalize(r.Name)
		if k == "" {
			continue
		}
		if old, ok := byKey[k]; ok && old.year >= r.Year {
			continue
		}
		byKey[k] = gradeEntry{key: k, grade: r.Grade, city: r.City, year: r.Year, name: r.Name}
	}
	entries := make([]gradeEntry, 0, len(byKey))
	for _, e := range byKey {
		entries = append(entries, e)
	}
	// 定序：Lookup 里的并列要稳定，否则同一批数据两次刷新可能给出不同级别
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].year != entries[j].year {
			return entries[i].year > entries[j].year
		}
		return entries[i].key < entries[j].key
	})
	return &GradeIndex{entries: entries, exact: byKey}
}

// Len 是映射表条数（给手动更新的回执用）。
func (g *GradeIndex) Len() int {
	if g == nil {
		return 0
	}
	return len(g.entries)
}

// Lookup 查一场比赛的级别：先精确，再模糊。
//
// 模糊命中要求**两边城市都已知时必须相同**。「石狮半程马拉松」对
// 「泉州石狮半程马拉松」相似度本来就高，再加城市校验，误标的空间就很小了；
// 城市有一边不知道时放行 —— 补位卡片偶尔只给到省。
func (g *GradeIndex) Lookup(name, city string) (string, bool) {
	if g == nil || len(g.entries) == 0 {
		return "", false
	}
	k := Normalize(name)
	if k == "" {
		return "", false
	}
	// 城市校验对精确命中同样生效：名字归一之后一模一样而城市不同，
	// 那是**两场同名的比赛**（小地方很常见），不是同一场的两种写法。
	cityOK := func(e gradeEntry) bool {
		return city == "" || e.city == "" || e.city == city
	}
	if e, ok := g.exact[k]; ok && cityOK(e) {
		return e.grade, true
	}
	best := gradeEntry{}
	bestScore := 0.0
	for _, e := range g.entries {
		if !cityOK(e) {
			continue
		}
		s := similarity(k, e.key)
		if s > bestScore {
			bestScore, best = s, e
		}
	}
	if bestScore >= gradeMinRatio && best.grade != "" {
		return best.grade, true
	}
	return "", false
}
