package store

import (
	"fmt"
	"time"

	"gorm.io/gorm"
)

// 赛事级别映射表（票 07）。
//
// 空窗期补进来的最酷场次没有田协级别（最酷不发布认证级别），而田协的 A/B/C
// 认证逐年基本不变 —— 所以把赛历接口里**往年**的 raceGrade 存成一张
// 「归一名 → 级别」的映射，给补位行兜底。
// 数据与赛历同源同一次抓取，不是第二个上游。

// RaceGradeMapModel 是一条「赛事名 → 田协认证级别」的映射。
type RaceGradeMapModel struct {
	ID uint `gorm:"primaryKey" json:"id"`
	// Key 是归一后的赛事名（去年份、去标点），映射按它精确命中。
	Key string `gorm:"size:191;uniqueIndex;not null" json:"key"`
	// Grade 是田协原文级别（A / B / C（属地办赛）/ 系列赛），照存不归一 ——
	// 与 race_events.grade 同一口径，前端才不用认两套值。
	Grade string `gorm:"size:32" json:"grade"`
	// Name 是原文名，排查「为什么这场是这个级别」时全靠它。
	Name      string `gorm:"size:191" json:"name"`
	City      string `gorm:"size:32" json:"city"`
	Year      int    `json:"year"`
	FetchedAt int64  `json:"fetchedAt"`
}

func (RaceGradeMapModel) TableName() string { return "race_grade_map" }

// ReplaceRaceGradeMap 整表替换映射表。
//
// 与赛历一样是「先删后插」：级别会调（A↔B），增量合并会把旧级别留在表里，
// 而全量才两千来条，一个事务换掉最便宜。
func ReplaceRaceGradeMap(db *gorm.DB, rows []RaceGradeMapModel) (int, error) {
	now := time.Now().Unix()
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("1 = 1").Delete(&RaceGradeMapModel{}).Error; err != nil {
			return err
		}
		for i := range rows {
			rows[i].ID = 0
			rows[i].FetchedAt = now
		}
		const batch = 200
		for i := 0; i < len(rows); i += batch {
			end := i + batch
			if end > len(rows) {
				end = len(rows)
			}
			if len(rows[i:end]) == 0 {
				continue
			}
			if err := tx.Create(rows[i:end]).Error; err != nil {
				return fmt.Errorf("写入级别映射第 %d~%d 条失败: %w", i, end, err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(rows), nil
}

// ListRaceGradeMap 取全部映射（两千来条，直接捞进内存建索引）。
func ListRaceGradeMap(db *gorm.DB) ([]RaceGradeMapModel, error) {
	var out []RaceGradeMapModel
	err := db.Find(&out).Error
	return out, err
}

// FillEmptyRaceGrades 按 race_id 给**还没有级别**的行补上级别，返回补了几行。
//
// 只填空是刻意的：已有级别的行一律不动。田协当年记录说这场没级别，
// 不能拿往年记录把它改成 A —— 那是覆盖上游的现值，不是兜底缺失值。
func FillEmptyRaceGrades(db *gorm.DB, grades map[string]string) (int, error) {
	n := 0
	for raceID, grade := range grades {
		if grade == "" {
			continue
		}
		res := db.Model(&RaceEventModel{}).
			Where("race_id = ? AND (grade IS NULL OR grade = '')", raceID).
			Update("grade", grade)
		if res.Error != nil {
			return n, res.Error
		}
		n += int(res.RowsAffected)
	}
	return n, nil
}
