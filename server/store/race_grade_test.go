package store

import "testing"

// 级别映射表（票 07）：整表替换 + 只给空级别兜底。
func TestRaceGradeMapAndFill(t *testing.T) {
	db := openTestDB(t).Gorm()
	rc := raceRow("1", "田协的一场", "2026-12-01", "广东省", "广州市", "", "full")
	rc.Source = RaceSourceRunchina
	rc.Grade = "A"
	zc := raceRow("zc:1", "最酷补的一场", "2027-01-10", "重庆市", "重庆市", "南岸区", "full")
	zc.Source = RaceSourceZuicool
	zc.Grade = "" // 补位行进来时就是没级别
	if _, err := ReplaceRaceEvents(db, []RaceEventModel{rc, zc}); err != nil {
		t.Fatal(err)
	}

	rows := []RaceGradeMapModel{
		{Key: "测试山城马拉松", Grade: "A", Name: "2025测试山城马拉松", City: "重庆市", Year: 2025},
		{Key: "另一场", Grade: "B", Name: "2024另一场", City: "南京市", Year: 2024},
	}
	if n, err := ReplaceRaceGradeMap(db, rows); err != nil || n != 2 {
		t.Fatalf("写入映射 n=%d err=%v", n, err)
	}
	got, err := ListRaceGradeMap(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("映射应有 2 条，实际 %d", len(got))
	}
	for _, g := range got {
		if g.FetchedAt == 0 {
			t.Errorf("映射行该盖抓取时间: %+v", g)
		}
	}

	// 整表替换：旧的一条不能留着，否则调过的级别会一直用旧值
	if _, err := ReplaceRaceGradeMap(db, rows[:1]); err != nil {
		t.Fatal(err)
	}
	if got, _ = ListRaceGradeMap(db); len(got) != 1 || got[0].Key != "测试山城马拉松" {
		t.Errorf("整表替换没生效: %+v", got)
	}

	// 只补空级别：已有级别的行一律不动（田协当年记录是现值，不是缺失）
	n, err := FillEmptyRaceGrades(db, map[string]string{"zc:1": "A", "1": "B", "查无此赛": "A"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("应只补 1 行（zc:1），实际 %d", n)
	}
	all, _ := ListRaceEvents(db, RaceFilter{Limit: 10})
	for _, r := range all {
		switch r.RaceID {
		case "zc:1":
			if r.Grade != "A" {
				t.Errorf("补位行没补上级别: %+v", r)
			}
		case "1":
			if r.Grade != "A" {
				t.Errorf("已有级别的行被覆盖了: %+v", r)
			}
		}
	}
}
