package store

import (
	"errors"

	"gorm.io/gorm"
)

// ErrAthleteNotFound 表示要删的档案不存在。
var ErrAthleteNotFound = errors.New("athlete not found")

// DeleteAthleteCascade 删掉一个档案**及其全部从属数据**。
//
// 为什么必须级联：库里没有外键约束（SQLite/MySQL 两条方言都没建），
// 而带 athlete_id 的表有八张 —— activities / hr_zones / pace_zones /
// cs_zones / seasons / race_results / platform_connections / sync_runs，
// 再加 activities 的三张子表（activity_streams / activity_metrics /
// activity_laps）。只删 athletes 那一行，其余全部变成永久孤儿：
//
//   - activity_streams 是最胖的（实测一场 ≈ 290KB），删个千场档案就白占 300MB；
//   - platform_connections 里是**加密的平台凭证**，删了档案它还在库里躺着。
//
// 全部走一个事务：中途失败整体回滚，不留「删了一半」的档案（用户无从判断
// 该不该再点一次删除）。
func DeleteAthleteCascade(db *gorm.DB, athleteID uint) error {
	return db.Transaction(func(tx *gorm.DB) error {
		// 子表用子查询定位，不先把 id 全查出来：一个档案可能上万场活动，
		// `IN (?,?,...万)` 会撞上 SQLite 的语句变量上限。
		actIDs := tx.Model(&ActivityModel{}).Select("id").Where("athlete_id = ?", athleteID)
		for _, child := range []any{
			&ActivityStreamModel{}, &ActivityMetricsModel{}, &ActivityLapModel{},
		} {
			if err := tx.Where("activity_id IN (?)", actIDs).Delete(child).Error; err != nil {
				return err
			}
		}
		for _, own := range []any{
			&ActivityModel{}, &HrZoneModel{}, &PaceZoneModel{}, &CsZoneModel{},
			&SeasonModel{}, &RaceResultModel{}, &PlatformConnectionModel{}, &SyncRunModel{},
		} {
			if err := tx.Where("athlete_id = ?", athleteID).Delete(own).Error; err != nil {
				return err
			}
		}
		res := tx.Where("id = ?", athleteID).Delete(&AthleteModel{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrAthleteNotFound // 回滚前面的空转
		}
		return nil
	})
}
