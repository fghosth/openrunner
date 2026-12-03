package zuicool

import "testing"

// 级别映射（票 07）：空窗补位的最酷场次没有田协级别，靠往年 raceGrade 推。
// 下面每一组都对着 2026-12-03 真实数据里出现过的情形。

func TestGradeIndexExact(t *testing.T) {
	idx := NewGradeIndex([]GradeRow{
		{Name: "2026重庆马拉松", Grade: "A", City: "重庆市", Year: 2026},
		{Name: "2026桐乡半程马拉松", Grade: "A", City: "嘉兴市", Year: 2026},
	})
	// 最酷带年份、可能带赞助商前缀，归一之后要能对上
	for _, name := range []string{"2027重庆马拉松", "2027 重庆马拉松", "重庆马拉松"} {
		if got, ok := idx.Lookup(name, "重庆市"); !ok || got != "A" {
			t.Errorf("Lookup(%q) = %q,%v，应为 A", name, got, ok)
		}
	}
	if _, ok := idx.Lookup("2027不存在马拉松", ""); ok {
		t.Error("不该命中的也命中了")
	}
}

// 级别会调（A↔B），往年的记录只是兜底，**近的那份更可信**。
func TestGradeIndexPrefersLatestYear(t *testing.T) {
	idx := NewGradeIndex([]GradeRow{
		{Name: "2024某半程马拉松", Grade: "A", City: "某市", Year: 2024},
		{Name: "2026某半程马拉松", Grade: "B", City: "某市", Year: 2026},
	})
	if got, _ := idx.Lookup("2027某半程马拉松", "某市"); got != "B" {
		t.Errorf("该取最近一年的级别，实际 %q", got)
	}
	// 顺序反过来建索引，结果必须一样（不能依赖插入顺序）
	idx2 := NewGradeIndex([]GradeRow{
		{Name: "2026某半程马拉松", Grade: "B", City: "某市", Year: 2026},
		{Name: "2024某半程马拉松", Grade: "A", City: "某市", Year: 2024},
	})
	if got, _ := idx2.Lookup("2027某半程马拉松", "某市"); got != "B" {
		t.Errorf("建索引顺序不该影响结果，实际 %q", got)
	}
}

// 模糊命中：最酷带赞助商前缀 / 城市前缀 / 「站」后缀，实测都靠这一档补上。
func TestGradeIndexFuzzy(t *testing.T) {
	idx := NewGradeIndex([]GradeRow{
		{Name: "2025茂名马拉松赛", Grade: "B", City: "茂名市", Year: 2025},
		{Name: "2026南京仙林半程马拉松", Grade: "A", City: "南京市", Year: 2026},
		{Name: "2025石狮半程马拉松", Grade: "C（属地办赛）", City: "泉州市", Year: 2025},
	})
	cases := []struct{ name, city, want string }{
		{"2027人民保险茂名马拉松赛", "茂名市", "B"},
		{"2027紫金农商银行南京仙林半程马拉松", "南京市", "A"},
		{"2027泉州石狮半程马拉松", "泉州市", "C（属地办赛）"},
	}
	for _, c := range cases {
		got, ok := idx.Lookup(c.name, c.city)
		if !ok || got != c.want {
			t.Errorf("Lookup(%q,%q) = %q,%v，应为 %q", c.name, c.city, got, ok, c.want)
		}
	}
}

// 城市校验是模糊命中的安全带：名字像但不在同一个市，就不许把级别贴过去。
func TestGradeIndexFuzzyNeedsSameCity(t *testing.T) {
	idx := NewGradeIndex([]GradeRow{
		{Name: "2026某某半程马拉松", Grade: "A", City: "甲市", Year: 2026},
	})
	if got, ok := idx.Lookup("2027某某半程马拉松", "乙市"); ok {
		t.Errorf("不同市不该命中，实际给了 %q", got)
	}
	// 城市有一边不知道时放行：补位卡片偶尔只给到省
	if got, ok := idx.Lookup("2027某某半程马拉松", ""); !ok || got != "A" {
		t.Errorf("城市未知时应放行，实际 %q,%v", got, ok)
	}
}

func TestGradeIndexIgnoresUnusableRows(t *testing.T) {
	idx := NewGradeIndex([]GradeRow{
		{Name: "2026没级别的赛", Grade: "", City: "甲市", Year: 2026},
		{Name: "", Grade: "A", City: "甲市", Year: 2026},
	})
	if idx.Len() != 0 {
		t.Errorf("空级别与空名字都不该进索引，实际 %d 条", idx.Len())
	}
	if _, ok := idx.Lookup("2026没级别的赛", "甲市"); ok {
		t.Error("没级别的记录不该被当成映射")
	}
	// 空索引不能炸（映射表还没建起来时就是这个状态）
	if _, ok := NewGradeIndex(nil).Lookup("2027重庆马拉松", "重庆市"); ok {
		t.Error("空索引不该命中")
	}
}
