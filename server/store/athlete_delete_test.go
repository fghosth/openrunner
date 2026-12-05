package store

import (
	"testing"

	"github.com/fghosth/openrunner/core"
)

// 删档案必须级联清空每一张从属表（票 03）。
//
// 库里没有外键约束，漏一张就留下永久孤儿；platform_connections 里还是加密凭证。
func TestDeleteAthleteCascadeClearsEveryTable(t *testing.T) {
	d := openTestDB(t)
	db := d.Gorm()
	athlete := &AthleteModel{Name: "待删"}
	if err := db.Create(athlete).Error; err != nil {
		t.Fatal(err)
	}
	aid := athlete.ID

	stream, act := lapTestStream()
	act.Laps = []core.Lap{{DistanceM: 1000, Secs: 300}, {DistanceM: 1000, Secs: 310}}
	actID, err := CreateActivityWithStream(db, aid, act, stream, "manual", "")
	if err != nil {
		t.Fatal(err)
	}
	// 其余七张表各造一行
	if err := db.Create(&HrZoneModel{AthleteID: aid, ValidFrom: "2026-01-01", ValidTo: "2026-12-31"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&PaceZoneModel{AthleteID: aid, ValidFrom: "2026-01-01", ValidTo: "2026-12-31"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&CsZoneModel{AthleteID: aid, ValidFrom: "2026-01-01", ValidTo: "2026-12-31"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&SeasonModel{AthleteID: aid, Name: "2026", StartDate: "2026-01-01", EndDate: "2026-12-31"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&RaceResultModel{AthleteID: aid, Date: "2026-03-01", DistanceM: 21097.5, TimeSecs: 5400}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&PlatformConnectionModel{AthleteID: aid, Platform: "garmin", CredentialEnc: []byte("xx")}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&SyncRunModel{AthleteID: aid, Platform: "garmin"}).Error; err != nil {
		t.Fatal(err)
	}

	if err := DeleteAthleteCascade(db, aid); err != nil {
		t.Fatal(err)
	}

	checks := map[string]any{
		"athletes":             &AthleteModel{},
		"activities":           &ActivityModel{},
		"activity_streams":     &ActivityStreamModel{},
		"activity_metrics":     &ActivityMetricsModel{},
		"activity_laps":        &ActivityLapModel{},
		"hr_zones":             &HrZoneModel{},
		"pace_zones":           &PaceZoneModel{},
		"cs_zones":             &CsZoneModel{},
		"seasons":              &SeasonModel{},
		"race_results":         &RaceResultModel{},
		"platform_connections": &PlatformConnectionModel{},
		"sync_runs":            &SyncRunModel{},
	}
	for table, model := range checks {
		var n int64
		if err := db.Model(model).Count(&n).Error; err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if n != 0 {
			t.Errorf("%s 还剩 %d 行孤儿", table, n)
		}
	}
	// activity_laps 用 activity_id 关联，单独按 id 再确认一次
	var laps int64
	if err := db.Model(&ActivityLapModel{}).Where("activity_id = ?", actID).Count(&laps).Error; err != nil {
		t.Fatal(err)
	}
	if laps != 0 {
		t.Errorf("activity_laps 还剩 %d 行（activity_id=%d）", laps, actID)
	}

	// 再删一次 → 不存在
	if err := DeleteAthleteCascade(db, aid); err != ErrAthleteNotFound {
		t.Errorf("重复删除应返回 ErrAthleteNotFound，实际 %v", err)
	}
}

// 别的档案不能被误删。
func TestDeleteAthleteCascadeLeavesOthers(t *testing.T) {
	db := openTestDB(t).Gorm()
	a := &AthleteModel{Name: "A"}
	b := &AthleteModel{Name: "B"}
	if err := db.Create(a).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(b).Error; err != nil {
		t.Fatal(err)
	}
	stream, act := lapTestStream()
	if _, err := CreateActivityWithStream(db, b.ID, act, stream, "manual", ""); err != nil {
		t.Fatal(err)
	}
	if err := DeleteAthleteCascade(db, a.ID); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := db.Model(&ActivityModel{}).Where("athlete_id = ?", b.ID).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("另一个档案的活动被误删：剩 %d", n)
	}
}
