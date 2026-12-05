package api

// 跑步分析端点（票 01~03）：GAP、最好成绩、时长曲线、分段。
//
// 全部是**本地从已存 Stream 现算**，不引入新上游、不新表、不需要重新导入。
// 代价是每次请求要解一遍流；PB 表要扫全场，所以单独做了耗时上限保护。

import (
	"errors"
	"net/http"
	"sort"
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
		// 设备分段优先（票 04）：表里有行就说明设备真的分过段。
		// 两者边界能差几百米，所以 source 必须如实返回，UI 不能拿自动分段冒充设备分段。
		if laps, err := store.GetActivityLaps(db, uint(activityID)); err == nil && len(laps) >= 2 {
			writeJSON(w, http.StatusOK, map[string]any{
				"splits": core.LapsToSplits(laps), "source": "device"})
			return
		}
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
		// scanned 必须是**真的扫了多少场**，不是记录条数。
		// 之前这里填 len(items)（=最好成绩条数），页面写着「已扫描最近 10 场跑步」，
		// 而实际扫了 200 多场 —— 数字看着合理但完全是错的，比不写更糟。
		// 口径与 computePersonalBests 的筛选条件逐字一致（同样的 has_stream + 非计划课），
		// 一次带索引的 count，不去解任何流。
		var scanned int64
		if err := db.Model(&store.ActivityModel{}).
			Where("athlete_id = ? AND sport = ? AND has_stream = ? AND is_planned = ?",
				uint(athleteID), string(core.SportRun), true, false).
			Count(&scanned).Error; err != nil {
			scanned = 0
		}
		writeJSON(w, http.StatusOK, map[string]any{"records": items, "scanned": scanned})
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

// handleActivityMatches 是同路线历史对比（票 05，Matched Activities）。
//
// 判据在 core.SameRoute（起终点 550m + 总距离 2km，与轨迹墙同源），这里只负责
// 取指纹、比成绩、给名次。**计划课不参与**：虚拟课没有真实 GPS，混进来会把
// 「这条路线你跑过 N 次」的 N 虚报出来。
func handleActivityMatches(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		athleteID, activityID, ok := activityIDsFrom(w, r)
		if !ok {
			return
		}
		var target store.ActivityModel
		if err := db.First(&target, "id = ? AND athlete_id = ?", uint(activityID), uint(athleteID)).Error; err != nil {
			writeError(w, http.StatusNotFound, "活动不存在")
			return
		}
		// 计划课不参与对比：它不是真实跑过的路线，混进来会让「跑过 N 次」虚报。
		// 必须在取指纹之前返回，否则下面按 is_planned=false 过滤时本场缺席、
		// 名次会算成 0（UI 显示「第 0 名」）。
		if target.IsPlanned {
			writeJSON(w, http.StatusOK, map[string]any{"matched": false, "reason": "planned"})
			return
		}
		mine := fingerprint(target)
		if !mine.Valid() {
			writeJSON(w, http.StatusOK, map[string]any{"matched": false, "reason": "no-gps"})
			return
		}
		var rows []store.ActivityModel
		if err := db.Where("athlete_id = ? AND is_planned = ?", uint(athleteID), false).
			Order("start_time DESC").Find(&rows).Error; err != nil {
			writeError(w, http.StatusInternalServerError, "查询失败")
			return
		}
		type match struct {
			ActivityID    uint    `json:"activityId"`
			Date          string  `json:"date"`
			Secs          float64 `json:"secs"`
			DistanceM     float64 `json:"distanceM"`
			PaceSecsPerKm float64 `json:"paceSecsPerKm"`
			// 与最快一场的**配速**差（秒/公里）。以前是总用时差，
			// 但名次也改成按配速排了，两者必须同口径，否则表里会出现
			// "第 2 名配速更快却排后面"这种自相矛盾。
			DeltaVsBest float64 `json:"deltaVsBestPaceSecs"`
			IsThisOne   bool    `json:"isThisOne"`
		}
		items := []match{}
		for _, a := range rows {
			if !SameRouteFor(a, mine) {
				continue
			}
			secs := activityDuration(&a)
			if secs <= 0 {
				continue
			}
			items = append(items, match{ActivityID: a.ID,
				Date:          time.Unix(a.StartTime, 0).Local().Format("2006-01-02"),
				Secs:          secs,
				DistanceM:     a.DistanceM,
				PaceSecsPerKm: secs / a.DistanceM * 1000,
				IsThisOne:     a.ID == uint(activityID)})
		}
		// 只有本场自己不算「匹配上」：count==1 时给 matched=false，
		// UI 就不会拿「这条路线你跑过 1 次」假装是个对比。
		if len(items) < 2 {
			writeJSON(w, http.StatusOK, map[string]any{"matched": false, "reason": "no-match"})
			return
		}
		// 名次按**配速**升序，不是总用时。同路线的判定允许总距离差 2km，
		// 按总用时排会出现"跑得慢的那场反而名次靠前"（距离短所以用时少），
		// 表里配速列和名次直接打架。配速才是"同一条路线谁跑得好"的公平口径。
		// 同配速按日期新的在前，保证名次稳定。
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].PaceSecsPerKm != items[j].PaceSecsPerKm {
				return items[i].PaceSecsPerKm < items[j].PaceSecsPerKm
			}
			return items[i].Date > items[j].Date
		})
		rank := 0
		for i, m := range items {
			if m.IsThisOne {
				rank = i + 1
				break
			}
		}
		// 兜底：本场没进列表（时长为 0 之类）就当没匹配上，
		// 绝不下发 rank=0 —— UI 会渲染成「第 0 名」。
		if rank == 0 {
			writeJSON(w, http.StatusOK, map[string]any{"matched": false, "reason": "no-match"})
			return
		}
		best := items[0]
		for i := range items {
			items[i].DeltaVsBest = items[i].PaceSecsPerKm - best.PaceSecsPerKm
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"matched": true, "count": len(items), "rank": rank,
			"best": best, "matches": items, "route": mine,
		})
	}
}

// SameRouteFor 把活动行折成路线指纹再比。
func SameRouteFor(a store.ActivityModel, mine core.RouteFingerprint) bool {
	return core.SameRoute(fingerprint(a), mine)
}

func fingerprint(a store.ActivityModel) core.RouteFingerprint {
	return core.RouteFingerprint{
		StartLat: a.StartLat, StartLon: a.StartLon, EndLat: a.EndLat, EndLon: a.EndLon,
		DistanceM: a.DistanceM,
	}
}
