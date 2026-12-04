package api

// 跑步分析端点（票 01~03）：GAP、最好成绩、时长曲线、分段。
//
// 全部是**本地从已存 Stream 现算**，不引入新上游、不新表、不需要重新导入。
// 代价是每次请求要解一遍流；PB 表要扫全场，所以单独做了耗时上限保护。

import (
	"errors"
	"net/http"
	"time"

	"github.com/fghosth/openrunner/core"
	"github.com/fghosth/openrunner/server/store"
	"gorm.io/gorm"
)

// activityStream 取出某场活动的 Stream（含存在性校验）。
func activityStream(db *gorm.DB, athleteID, activityID uint) (*store.ActivityModel, core.Stream, error) {
	m, err := store.GetActivity(db, athleteID, activityID)
	if err != nil {
		return nil, core.Stream{}, err
	}
	sm, err := store.GetStream(db, m.ID)
	if err != nil {
		return nil, core.Stream{}, err
	}
	st, err := core.UnmarshalStream(sm.Data)
	if err != nil {
		return nil, core.Stream{}, err
	}
	return m, st, nil
}

func activityDuration(m *store.ActivityModel) float64 {
	if m.TimerSecs > 0 {
		return float64(m.TimerSecs)
	}
	return float64(m.DurationSecs)
}

func handleActivityGap(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		athleteID, activityID, ok := activityIDsFrom(w, r)
		if !ok {
			return
		}
		m, st, err := activityStream(db, uint(athleteID), uint(activityID))
		if err != nil {
			writeStreamError(w, err)
			return
		}
		dur := activityDuration(m)
		res := core.GradeAdjustedRun(st.DistanceM, st.AltitudeM, dur, 0)
		writeJSON(w, http.StatusOK, map[string]any{
			"gapSecsPerKm":      res.GapSecsPerKm(dur),
			"actualSecsPerKm":   res.ActualSecsPerKm(dur),
			"adjustedDistanceM": res.AdjustedDistanceM,
			"actualDistanceM":   res.ActualDistanceM,
			"elevationGainM":    res.ElevationGainM,
			"flat":              res.Flat,
			"segments":          res.Segments,
			"model":             "minetti-2002",
		})
	}
}

func handleActivityEfforts(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		athleteID, activityID, ok := activityIDsFrom(w, r)
		if !ok {
			return
		}
		_, st, err := activityStream(db, uint(athleteID), uint(activityID))
		if err != nil {
			writeStreamError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"efforts": core.RunBestEfforts(st),
			"power":   core.MeanMaxCurve(st.Power, st.RecIntervalSecs, core.DefaultCurveDurations),
			"speed":   core.MeanMaxCurve(st.SpeedKph, st.RecIntervalSecs, core.DefaultCurveDurations),
		})
	}
}

func handleActivitySplits(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		athleteID, activityID, ok := activityIDsFrom(w, r)
		if !ok {
			return
		}
		_, st, err := activityStream(db, uint(athleteID), uint(activityID))
		if err != nil {
			writeStreamError(w, err)
			return
		}
		// 票 04 的「设备分段」需要 FIT/TCX 导入时落 Lap，尚未做；现在一律按每公里
		// 自动切，并在响应里如实标 source，UI 要显示成「自动每公里」而不是假装设备分段。
		splits := core.KilometerSplits(st.DistanceM, st.AltitudeM, st.HeartRate, st.RecIntervalSecs)
		writeJSON(w, http.StatusOK, map[string]any{"splits": splits, "source": "auto-km"})
	}
}

// handleBestEfforts 是跨活动的最好成绩表（个人最佳页）。
//
// **不自己扫流**：距离类与时长类都由 computePersonalBests 一趟扫完（它同时被
// /personal-best 与 ai-prompt 使用，两处逻辑不许漂移），这里只补日期和截断说明。
func handleBestEfforts(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		athleteID, ok := athleteIDFrom(w, r)
		if !ok {
			return
		}
		if ok, err := store.AthleteExists(db, uint(athleteID)); err != nil {
			writeError(w, http.StatusInternalServerError, "查询失败")
			return
		} else if !ok {
			writeError(w, http.StatusNotFound, "Athlete 不存在")
			return
		}
		best, err := computePersonalBests(db, uint(athleteID))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "查询失败")
			return
		}
		type record struct {
			pbResult
			Date string `json:"date"`
		}
		items := make([]record, 0, len(best))
		for _, b := range best {
			if b.ActivityID == 0 {
				continue // 没有来源活动的空位不展示
			}
			items = append(items, record{pbResult: b,
				Date: time.Unix(b.ActivityStart, 0).Local().Format("2006-01-02")})
		}
		writeJSON(w, http.StatusOK, map[string]any{"records": items, "scanned": len(items)})
	}
}

// athleteIDFrom 取路径里的 athleteId。
func athleteIDFrom(w http.ResponseWriter, r *http.Request) (int64, bool) {
	athleteID, err := pathValueID(r, "athleteId")
	if err != nil {
		writeError(w, http.StatusBadRequest, "非法 athleteId")
		return 0, false
	}
	return athleteID, true
}

// activityIDsFrom 取 athleteId + activityId。
func activityIDsFrom(w http.ResponseWriter, r *http.Request) (int64, int64, bool) {
	athleteID, ok := athleteIDFrom(w, r)
	if !ok {
		return 0, 0, false
	}
	activityID, err := pathValueID(r, "activityId")
	if err != nil {
		writeError(w, http.StatusBadRequest, "非法 activityId")
		return 0, 0, false
	}
	return athleteID, activityID, true
}

func writeStreamError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(w, http.StatusNotFound, "该活动无 Stream 数据")
	default:
		writeError(w, http.StatusInternalServerError, "查询失败")
	}
}
