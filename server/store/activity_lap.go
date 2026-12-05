package store

import (
	"time"

	"github.com/fghosth/openrunner/core"
	"gorm.io/gorm"
)

// unixOrZero / timeOrZero：零时刻与 0 互相映射，避免 time.Time{} 的 -6795229488
// 落进 int64 列（MySQL 会直接拒绝，SQLite 存下个荒谬值再显示成公元前一万年）。
func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func timeOrZero(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0)
}

// ActivityLapModel 是设备分段（票 04）。
//
// 只在设备真的给了分段时落库；FIT/TCX/GPX 里没有分段或只有一段时**不落**，
// 展示层退化成自动每公里分段。这样「表里有行」就等于「这是设备分段」，
// 不需要再存一个来源标记去区分自动切的那套（它压根不入库）。
type ActivityLapModel struct {
	ID         uint    `gorm:"primaryKey" json:"id"`
	ActivityID uint    `gorm:"index:activity_laps_activity_idx;not null" json:"activityId"`
	Idx        int     `json:"idx"` // 1-based，展示顺序
	StartTime  int64   `json:"startTime"`
	DistanceM  float64 `json:"distanceM"`
	Secs       float64 `json:"secs"`
	AvgHr      float64 `json:"avgHr"`
	ElevationM float64 `json:"elevationM"`
}

func (ActivityLapModel) TableName() string { return "activity_laps" }

// SaveActivityLaps 覆盖式写入某场活动的分段。
//
// 走调用方的 tx：导入路径里活动、流、分段必须同生同死，
// 否则一次失败会留下「有活动没分段」的半条数据，重导入时又被去重跳过，
// 分段就永远补不回来了。
func SaveActivityLaps(tx *gorm.DB, activityID uint, laps []core.Lap) error {
	if len(laps) == 0 {
		return nil
	}
	if err := tx.Where("activity_id = ?", activityID).Delete(&ActivityLapModel{}).Error; err != nil {
		return err
	}
	rows := make([]ActivityLapModel, 0, len(laps))
	for i, l := range laps {
		rows = append(rows, ActivityLapModel{
			ActivityID: activityID, Idx: i + 1, StartTime: unixOrZero(l.StartTime),
			DistanceM: l.DistanceM, Secs: l.Secs, AvgHr: l.AvgHr, ElevationM: l.ElevationM,
		})
	}
	return tx.Create(&rows).Error
}

// GetActivityLaps 读回设备分段（按顺序）。没有则返回 nil。
func GetActivityLaps(db *gorm.DB, activityID uint) ([]core.Lap, error) {
	var rows []ActivityLapModel
	if err := db.Where("activity_id = ?", activityID).Order("idx ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make([]core.Lap, 0, len(rows))
	for _, r := range rows {
		out = append(out, core.Lap{Index: r.Idx, StartTime: timeOrZero(r.StartTime),
			DistanceM: r.DistanceM, Secs: r.Secs, AvgHr: r.AvgHr, ElevationM: r.ElevationM})
	}
	return out, nil
}
