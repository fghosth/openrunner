// Package api 定义 server 的 HTTP API（S3 黑盒接缝）。
//
// NewMux 组装完整路由：/health、/api/auth/*（公开）、/api/*（需登录）、
// 以及可选的 SPA 回退（生产由 web.Handler 提供，测试传 nil）。
package api

import (
	"encoding/json"
	"log"
	"net/http"

	"gorm.io/gorm"
)

func NewMux(db *gorm.DB, version string, spa http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", Health(db, version))
	mux.HandleFunc("GET /api/health", Health(db, version))

	mux.HandleFunc("GET /api/auth/status", handleAuthStatus(db))
	// 认证端点限流（票 06）：login 5 次/分钟、setup 1 次/分钟，按 IP 分桶
	mux.Handle("POST /api/auth/setup", rateLimitAuth(newRateLimiter(1, 1), handleAuthSetup(db)))
	mux.Handle("POST /api/auth/login", rateLimitAuth(newRateLimiter(5, 5), handleAuthLogin(db)))
	// 改密：先 requireAuth（只有已登录者能改自己的密码），再按 IP 限流。
	// 顺序有意如此 —— 若限流在外层，未登录的请求也能消耗配额，反而能用来耗干受害者的桶。
	mux.Handle("POST /api/auth/password", requireAuth(db, rateLimitAuth(newRateLimiter(5, 5), handleAuthChangePassword(db))))

	mux.HandleFunc("GET /api/athletes", requireAuth(db, handleAthleteList(db)))
	mux.HandleFunc("POST /api/athletes", requireAuth(db, handleAthleteCreate(db)))
	mux.HandleFunc("PUT /api/athletes/{id}", requireAuth(db, handleAthleteUpdate(db)))
	mux.HandleFunc("DELETE /api/athletes/{id}", requireAuth(db, handleAthleteDelete(db)))

	mux.HandleFunc("POST /api/athletes/{athleteId}/activities", requireAuth(db, handleActivityCreate(db)))
	mux.HandleFunc("POST /api/athletes/{athleteId}/activities/import", requireAuth(db, handleActivityImport(db)))
	mux.HandleFunc("POST /api/athletes/{athleteId}/activities/import-batch", requireAuth(db, handleActivityImportBatch(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/activities", requireAuth(db, handleActivityList(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/activities/{activityId}", requireAuth(db, handleActivityDetail(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/activities/{activityId}/stream", requireAuth(db, handleActivityStream(db)))
	mux.HandleFunc("POST /api/athletes/{athleteId}/activities/{activityId}/recompute", requireAuth(db, handleActivityRecompute(db)))
	mux.HandleFunc("PUT /api/athletes/{athleteId}/activities/{activityId}", requireAuth(db, handleActivityUpdate(db)))
	mux.HandleFunc("DELETE /api/athletes/{athleteId}/activities/{activityId}", requireAuth(db, handleActivityDelete(db)))
	mux.HandleFunc("POST /api/athletes/{athleteId}/recompute-all", requireAuth(db, handleRecomputeAll(db)))
	mux.HandleFunc("POST /api/athletes/{athleteId}/coach/week-check", requireAuth(db, handleCoachWeekCheck(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/coach/paces", requireAuth(db, handleCoachPaces(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/coach/predict", requireAuth(db, handleCoachPredict(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/activities/{activityId}/coach/analysis", requireAuth(db, handleCoachAnalysis(db)))

	mux.HandleFunc("GET /api/athletes/{athleteId}/hr-zones", requireAuth(db, handleHrZoneList(db)))
	mux.HandleFunc("PUT /api/athletes/{athleteId}/hr-zones", requireAuth(db, handleHrZoneUpsert(db)))
	mux.HandleFunc("DELETE /api/athletes/{athleteId}/hr-zones/{zoneId}", requireAuth(db, handleHrZoneDelete(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/hr-observed", requireAuth(db, handleObservedHr(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/pace-zones", requireAuth(db, handlePaceZoneList(db)))
	mux.HandleFunc("PUT /api/athletes/{athleteId}/pace-zones", requireAuth(db, handlePaceZoneUpsert(db)))
	mux.HandleFunc("DELETE /api/athletes/{athleteId}/pace-zones/{zoneId}", requireAuth(db, handlePaceZoneDelete(db)))

	mux.HandleFunc("GET /api/athletes/{athleteId}/seasons", requireAuth(db, handleSeasonList(db)))
	mux.HandleFunc("PUT /api/athletes/{athleteId}/seasons", requireAuth(db, handleSeasonUpsert(db)))
	mux.HandleFunc("DELETE /api/athletes/{athleteId}/seasons/{seasonId}", requireAuth(db, handleSeasonDelete(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/pmc", requireAuth(db, handleAthletePMC(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/activities/tracks", requireAuth(db, handleActivityTracks(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/track-centers", requireAuth(db, handleTrackCenters(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/stats/annual", requireAuth(db, handleAnnualStats(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/dashboard", requireAuth(db, handleDashboard(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/personal-best", requireAuth(db, handlePersonalBest(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/race-results", requireAuth(db, handleRaceResultList(db)))
	mux.HandleFunc("POST /api/athletes/{athleteId}/race-results", requireAuth(db, handleRaceResultCreate(db)))
	mux.HandleFunc("PUT /api/athletes/{athleteId}/race-results/{id}", requireAuth(db, handleRaceResultUpdate(db)))
	mux.HandleFunc("DELETE /api/athletes/{athleteId}/race-results/{id}", requireAuth(db, handleRaceResultDelete(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/banister", requireAuth(db, handleBanister(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/ai-prompt", requireAuth(db, handleAIPrompt(db)))
	mux.HandleFunc("GET /api/platforms", requireAuth(db, handlePlatformMeta(db)))
	// 赛历是全局数据（全国一份），不挂档案
	mux.HandleFunc("GET /api/races/summary", requireAuth(db, handleRacesSummary(db)))
	mux.HandleFunc("GET /api/races", requireAuth(db, handleRacesList(db)))
	mux.HandleFunc("POST /api/races/refresh", requireAuth(db, handleRacesRefresh(db)))
	// 级别映射：田协往年的 raceGrade → 空级别的补位场次，可单独手动更新
	mux.HandleFunc("POST /api/races/grades", requireAuth(db, handleRacesGrades(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/export", requireAuth(db, handleExport(db)))
	mux.HandleFunc("POST /api/athletes/{athleteId}/import", requireAuth(db, handleImportJSON(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/poster.svg", requireAuth(db, handleAnnualPoster(db)))

	mux.HandleFunc("GET /api/athletes/{athleteId}/platforms", requireAuth(db, handlePlatformList(db)))
	mux.HandleFunc("PUT /api/athletes/{athleteId}/platforms/{platform}", requireAuth(db, handlePlatformUpsert(db)))
	mux.HandleFunc("DELETE /api/athletes/{athleteId}/platforms/{platform}", requireAuth(db, handlePlatformDelete(db)))
	mux.HandleFunc("POST /api/athletes/{athleteId}/platforms/{platform}/sync", requireAuth(db, handlePlatformSync(db)))

	mux.HandleFunc("GET /api/athletes/{athleteId}/cs-zones", requireAuth(db, handleCsZoneList(db)))
	mux.HandleFunc("PUT /api/athletes/{athleteId}/cs-zones", requireAuth(db, handleCsZoneUpsert(db)))
	mux.HandleFunc("DELETE /api/athletes/{athleteId}/cs-zones/{zoneId}", requireAuth(db, handleCsZoneDelete(db)))
	mux.HandleFunc("POST /api/athletes/{athleteId}/fit-cs", requireAuth(db, handleFitCS(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/activities/{activityId}/dbal", requireAuth(db, handleActivityDBal(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/activities/{activityId}/wbal", requireAuth(db, handleActivityWBal(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/activities/{activityId}/gap", requireAuth(db, handleActivityGap(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/activities/{activityId}/efforts", requireAuth(db, handleActivityEfforts(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/activities/{activityId}/splits", requireAuth(db, handleActivitySplits(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/best-efforts", requireAuth(db, handleBestEfforts(db)))
	mux.HandleFunc("GET /api/athletes/{athleteId}/activities/{activityId}/matches", requireAuth(db, handleActivityMatches(db)))

	if spa != nil {
		mux.Handle("/", spa)
	}
	return mux
}

// Health 返回存活探针：服务版本与数据库连通性。
func Health(db *gorm.DB, version string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		database := "ok"
		if sqlDB, err := db.DB(); err != nil {
			database = "error"
		} else if err := sqlDB.Ping(); err != nil {
			database = "error"
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"status":   "ok",
			"version":  version,
			"database": database,
		})
	}
}

// writeJSON 先序列化到内存再写，**不**先写状态头。
//
// 为什么：json.Encoder 遇到 NaN/±Inf 会在「200 已经发出之后」失败，
// 客户端拿到「成功 + 半截 JSON」，而错误被吞掉、日志里什么都没有 ——
// 排查这种偶发问题是最贵的。先 marshal 的话失败发生在写头之前，
// 还能诚实地回 500。
//
// 代价是响应体多驻留一份内存；本服务的响应都是单档案量级（最大的是
// /export，它走自己的流式写出，不经过这里）。
func writeJSON(w http.ResponseWriter, code int, body any) {
	buf, err := json.Marshal(body)
	if err != nil {
		log.Printf("序列化响应失败（%T）: %v", body, err)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"服务器内部错误（响应序列化失败）"}` + "\n"))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(append(buf, '\n'))
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
