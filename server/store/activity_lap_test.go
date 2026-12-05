package store

import (
	"testing"
	"time"

	"github.com/fghosth/openrunner/core"
)

// 设备分段落库/读回（票 04）。
func TestActivityLapsRoundTrip(t *testing.T) {
	db := openTestDB(t).Gorm()
	laps := []core.Lap{
		{Index: 1, DistanceM: 1000, Secs: 300, AvgHr: 150, ElevationM: 5, StartTime: time.Now()},
		{Index: 2, DistanceM: 400, Secs: 100, AvgHr: 155},
	}
	if err := SaveActivityLaps(db, 42, laps); err != nil {
		t.Fatal(err)
	}
	got, err := GetActivityLaps(db, 42)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("应读回 2 段，实际 %d", len(got))
	}
	if got[0].Index != 1 || got[1].Index != 2 {
		t.Errorf("顺序必须保持：%+v", got)
	}
	if got[0].DistanceM != 1000 || got[0].Secs != 300 || got[0].AvgHr != 150 || got[0].ElevationM != 5 {
		t.Errorf("第一段字段不对：%+v", got[0])
	}
	if got[0].StartTime.IsZero() {
		t.Error("StartTime 丢了")
	}
	if !got[1].StartTime.IsZero() {
		t.Error("零时刻不该被存成公元前一万年")
	}

	// 覆盖式写入：重复保存不能累加出双倍分段
	if err := SaveActivityLaps(db, 42, laps[:1]); err != nil {
		t.Fatal(err)
	}
	got, _ = GetActivityLaps(db, 42)
	if len(got) != 1 {
		t.Errorf("重存后应只剩 1 段，实际 %d", len(got))
	}

	// 空分段不落库也不清空已有数据？—— 必须**保持原样**：
	// 导入路径只在设备真给了分段时调用，传空表示「这次没有信息」，
	// 不该把已有的设备分段抹掉。
	if err := SaveActivityLaps(db, 42, nil); err != nil {
		t.Fatal(err)
	}
	got, _ = GetActivityLaps(db, 42)
	if len(got) != 1 {
		t.Errorf("传空不该删除已有分段，实际剩 %d 段", len(got))
	}
	if none, err := GetActivityLaps(db, 999); err != nil || none != nil {
		t.Errorf("没分段的活动应返回 nil，实际 %+v / %v", none, err)
	}
}

// 路线指纹回填（票 05）：AutoMigrate 给既有行加的新列是 **NULL 不是 0**，
// 回填条件漏掉 NULL 就会静默空转，老活动永远匹配不上同路线。
func TestBackfillRouteEndpointsFillsLegacyRows(t *testing.T) {
	db := openTestDB(t).Gorm()
	stream, act := lapTestStream()
	if _, err := CreateActivityWithStream(db, 1, act, stream, "manual", ""); err != nil {
		t.Fatal(err)
	}
	// 模拟升级前的老行：把指纹抹成 NULL
	if err := db.Exec("UPDATE activities SET start_lat = NULL, start_lon = NULL, end_lat = NULL, end_lon = NULL").Error; err != nil {
		t.Fatal(err)
	}
	n, err := BackfillRouteEndpoints(db)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("应回填 1 场，实际 %d", n)
	}
	var got ActivityModel
	if err := db.First(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.StartLat == 0 || got.EndLat == 0 {
		t.Errorf("指纹没补上：%+v", got)
	}
	// 再跑一次必须空转（不重复解流）
	if n, _ := BackfillRouteEndpoints(db); n != 0 {
		t.Errorf("第二次应空转，实际补了 %d 场", n)
	}
}

// lapTestStream 一条带 GPS 的跑步流（起点 31.2 → 终点 31.21）。
func lapTestStream() (core.Stream, core.Activity) {
	st := core.Stream{RecIntervalSecs: 1}
	act := core.Activity{Sport: core.SportRun, Distance: 3000}
	for i := 0; i < 300; i++ {
		st.Latitude = append(st.Latitude, 31.2+float64(i)*1e-4)
		st.Longitude = append(st.Longitude, 121.5)
		st.SpeedKph = append(st.SpeedKph, 12)
		st.DistanceM = append(st.DistanceM, float64(i)*10)
	}
	return st, act
}

// 删活动必须连带删分段：activity_laps 没有外键约束，漏掉就是永久孤儿行。
func TestDeleteActivityRemovesLaps(t *testing.T) {
	db := openTestDB(t).Gorm()
	stream, act := lapTestStream()
	act.Laps = []core.Lap{{DistanceM: 1000, Secs: 300}, {DistanceM: 1000, Secs: 310}}
	id, err := CreateActivityWithStream(db, 1, act, stream, "manual", "")
	if err != nil {
		t.Fatal(err)
	}
	if laps, _ := GetActivityLaps(db, id); len(laps) != 2 {
		t.Fatalf("前置：应有 2 段，实际 %d", len(laps))
	}
	if err := DeleteActivity(db, 1, id); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := db.Model(&ActivityLapModel{}).Where("activity_id = ?", id).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("删活动后分段应清空，实际剩 %d 行孤儿", n)
	}
}
