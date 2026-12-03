package api

// 赛历（马拉松赛事日历）接口。
//
// 与活动/成绩不同，赛历是**全局数据**：全国一份，所有档案共用，所以路由不挂在
// /athletes/{id} 下面。来源接口无鉴权无验证码，因此可以全自动定期拉取 ——
// 这点和成绩查询那条必须人来过验证码的路子完全不同。

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fghosth/openrunner/core/races"
	"github.com/fghosth/openrunner/core/zuicool"
	"github.com/fghosth/openrunner/server/store"
	"gorm.io/gorm"
)

// racesBaseURL 可被测试覆盖（指向 httptest）。生产为空 → 用 core 侧默认地址。
var racesBaseURL = ""

func newRacesClient() *races.Client {
	c := races.NewClient()
	if racesBaseURL != "" {
		c.BaseURL = racesBaseURL
	}
	return c
}

// raceRefreshTimeout 是一次全量拉取的预算。七页请求，正常几秒就完；
// 给 2 分钟是为了上游慢的时候不至于吊死连接。
const raceRefreshTimeout = 2 * time.Minute

// raceRefreshMu 保证同一时刻只有一次拉取在跑：手动点「立即更新」和每周定时
// 撞上的时候，打两次上游纯属浪费，还可能被风控。
var raceRefreshMu sync.Mutex

// ErrRefreshInProgress 是「已经有一次刷新在跑」的哨兵错误。
// 用 errors.Is 判断而不是 strings.Contains(err,"进行中") —— 后者把两条不同刷新
// 的文案耦合在一起，改一个字就静默把 409 降级成 502。
var ErrRefreshInProgress = errors.New("已有一次更新在进行中，请稍后再试")

// RaceRefreshResult 是一次刷新的结果。
type RaceRefreshResult struct {
	Imported int `json:"imported"`
	// Registrations 是本次配上报名信息的场数。必须回报：否则「已更新 415 场」
	// 会盖住「报名数据一条都没配上」，用户看到的还是上周的截止日期。
	Registrations int `json:"registrations"`
	// RegNote 是报名那一步的失败原因。赛历已经写进库了，报名失败不该推翻它，
	// 但也不能装成成功 —— 空着就是真的没出错。
	RegNote    string `json:"regNote,omitempty"`
	LastSyncAt int64  `json:"lastSyncAt"`
	// Note 是这次刷新的中性说明（目前只有「上游还没跨年」一种）。
	// 与 RegNote 一样是直接给用户看的文案，走 note 而不是 error：
	// 空窗每年冬天都发生一次，标红会让人去查一个不存在的故障。
	Note string `json:"note,omitempty"`
}

// RefreshRaceCalendar 拉一次全量并整表替换。手动与定时共用这一份实现。
//
// 失败时把原因写进 meta 但不覆盖上次的成功时间 —— 地图页要能同时说清
// 「数据是 3 天前更新的」和「最近一次更新失败了」。
func RefreshRaceCalendar(db *gorm.DB) (*RaceRefreshResult, error) {
	if !raceRefreshMu.TryLock() {
		return nil, ErrRefreshInProgress
	}
	defer raceRefreshMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), raceRefreshTimeout)
	defer cancel()

	client := newRacesClient()
	// 一次抓取拿**全部年份**：赛历只要当年及以后，但级别映射表要靠往年（票 07）。
	// 分两次拉等于让上游白答一遍同样的十几页。
	all, err := client.ListAllYears(ctx)
	meta, _ := store.GetRaceCalendarMeta(db)
	if err != nil {
		msg := strings.TrimPrefix(err.Error(), "races: ")
		if len(msg) > 480 {
			msg = msg[:480]
		}
		_ = store.SaveRaceCalendarMeta(db, meta.LastSyncAt, meta.Total, msg, meta.Note)
		return nil, err
	}
	// 映射表建在护栏**之前**：空窗期赛历不更新，而补位行正是靠映射才有级别。
	// 但它坏了**不该拖垮赛历** —— 级别是锦上添花，地图空了才是事故。
	if _, err := rebuildRaceGradeMap(db, all); err != nil {
		log.Printf("级别映射更新失败（赛历照常更新）: %v", err)
	}
	rows := make([]store.RaceEventModel, 0, len(all))
	for _, r := range all {
		if !client.KeepYear(r.Date) {
			continue
		}
		rows = append(rows, store.RaceEventModel{
			RaceID: r.ID, Name: r.Name, Date: r.Date, Year: r.Year(), Grade: r.Grade,
			Province: r.Province, City: r.City, District: r.District,
			Categories: races.JoinCategories(r.Categories), Scale: r.Scale,
			Source: store.RaceSourceRunchina,
		})
	}
	// 空窗护栏：一条「当年及以后」都没拉到 = 上游还没跨年，不是今年没有比赛。
	// 田协每年 12 月中旬到次年 1 月才公布次年目录（2026 目录是 2025-12-19 发的），
	// 而整表替换是**先删后插**，拿空列表去替换会把现有赛历删光，地图页要空白好几周。
	// 宁可不更新也不清空 —— 与 core/zuicool 的 ErrNoCards 是同一条纪律：
	// 抓取器坏掉的样子就是「一切正常，结果为空」。
	if len(rows) == 0 {
		note := calendarGapNote(time.Now().Year())
		// 上游答话了（没被风控），所以清掉 lastError；LastSyncAt 不动 ——
		// 它表示「库里这份数据是哪次成功写入的」，这次什么都没写。
		_ = store.SaveRaceCalendarMeta(db, meta.LastSyncAt, meta.Total, "", note)
		return &RaceRefreshResult{Note: note, LastSyncAt: meta.LastSyncAt}, nil
	}
	n, err := store.ReplaceRaceEvents(db, rows)
	if err != nil {
		_ = store.SaveRaceCalendarMeta(db, meta.LastSyncAt, meta.Total, "写入失败: "+err.Error(), meta.Note)
		return nil, err
	}
	at := time.Now().Unix()
	if err := store.SaveRaceCalendarMeta(db, at, n, "", ""); err != nil {
		return nil, err
	}
	return &RaceRefreshResult{Imported: n, LastSyncAt: at}, nil
}

// calendarGapNote 是「上游还没跨年」时给用户看的说明。
//
// 每年 12 月到次年 1 月都会命中一次，所以它是状态不是故障：措辞要给出下一步
// （等田协公布目录）并说清现在看到的是旧数据，而不是让人以为同步坏了。
func calendarGapNote(year int) string {
	return fmt.Sprintf("上游赛历暂无 %d 年及以后的场次（田协通常在 12 月中旬至次年 1 月公布次年目录），已沿用上次数据", year)
}

// calendarGapFillNote 是「空窗期已经用最酷补了 N 场」的说明（票 06）。
//
// 必须说清两件事：这些场次**不是田协确认的**（所以级别与规模是空的、
// 日期还可能改），以及它们是从报名页来的。只写「补了 18 场」会让人以为
// 赛历已经全了 —— 而最酷只代理一部分赛事。
func calendarGapFillNote(years []int, n int) string {
	ys := make([]string, 0, len(years))
	for _, y := range years {
		ys = append(ys, strconv.Itoa(y))
	}
	return fmt.Sprintf("%s 年赛历田协尚未公布，已按最酷报名页补 %d 场（未经田协确认，级别与规模未标注，日期以组委会公告为准）",
		strings.Join(ys, "、"), n)
}

// StartRaceCalendarScheduler 启动赛历定期更新循环（由 main 调用一次，ctx 取消即停）。
//
// 循环体放在 api 包而不是 main，是为了能连着 racesBaseURL 一起测 ——
// 调度逻辑最容易出错的地方正是「什么时候真的去打上游」。
func StartRaceCalendarScheduler(ctx context.Context, db *gorm.DB, interval time.Duration) {
	if interval <= 0 {
		interval = defaultRaceRefreshInterval
	}
	go func() {
		// 旧年份自愈：KeepYear 只过滤新拉的数据，而下面只在**空表**时补拉，
		// 所以升级前同步过的实例会把旧年份挂到下一次定时替换（最长 7 天）。
		// 启动时直接清掉 —— 删的正是 KeepYear 下次也不会留下的行，幂等且不用打上游。
		year := time.Now().Year()
		if n, err := store.CountRaceEventsBeforeYear(db, year); err == nil && n > 0 {
			// 自愈也要过空窗护栏：跨年那几周库里全是去年的比赛，删完就空表，
			// 而上游这时候一条当年的都没有（要等次年目录公布）。删了要空几周，
			// 不删只是多留一版旧赛历 —— 后者明显更可接受。
			keep, kerr := store.CountRaceEventsFromYear(db, year)
			switch {
			case kerr != nil:
				log.Printf("赛历自愈失败（数当年场次）: %v", kerr)
			case keep == 0:
				if meta, err := store.GetRaceCalendarMeta(db); err == nil {
					_ = store.SaveRaceCalendarMeta(db, meta.LastSyncAt, meta.Total, meta.LastError, calendarGapNote(year))
				}
				log.Printf("赛历自愈跳过：库里没有 %d 年的比赛，删掉旧年份会让赛历空到上游公布次年目录", year)
			default:
				if del, err := store.DeleteRaceEventsBeforeYear(db, year); err == nil {
					log.Printf("赛历自愈：清掉早于 %d 年的残留 %d 行", year, del)
				} else {
					log.Printf("赛历自愈失败（清旧年份）: %v", err)
				}
			}
		}
		// 空表先拉一次：否则新装实例的地图要空整整一周，看起来像坏了
		if n, err := store.CountRaceEvents(db); err == nil && n == 0 {
			refreshRaceCalendarLogged(db, "首次拉取")
		}
		for {
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			refreshRaceCalendarLogged(db, "定时更新")
		}
	}()
}

// defaultRaceRefreshInterval 是赛历的更新周期。上游是官方赛历，
// 一周足够 —— 更勤快只会增加被风控的概率，赛事也不会变那么快。
const defaultRaceRefreshInterval = 7 * 24 * time.Hour

func refreshRaceCalendarLogged(db *gorm.DB, why string) {
	res, err := RefreshRaceCalendar(db)
	if err != nil {
		log.Printf("赛历%s失败: %v", why, err)
		return
	}
	log.Printf("赛历%s完成：写入 %d 场", why, res.Imported)
	// 报名数据跟在赛历后面：它要拿刚写进去的 race_events 做匹配，
	// 顺序反了就会拿旧名单去配新比赛，新上架的比赛这一轮全配不上。
	refreshRaceRegistrationsLogged(db, why)
}

// raceFilterFromQuery 把 URL 查询参数翻成 store 层筛选条件。
func raceFilterFromQuery(r *http.Request) store.RaceFilter {
	f := store.RaceFilter{
		Province: strings.TrimSpace(r.URL.Query().Get("province")),
		City:     strings.TrimSpace(r.URL.Query().Get("city")),
		District: strings.TrimSpace(r.URL.Query().Get("district")),
		Category: strings.TrimSpace(r.URL.Query().Get("category")),
		Name:     strings.TrimSpace(r.URL.Query().Get("name")),
		// 级别是上游原文，精确匹配；「未标注」是 summary 里空值的占位名，翻回 IS NULL/空
		Grade: strings.TrimSpace(r.URL.Query().Get("grade")),
	}
	if y, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("year"))); err == nil && y > 0 {
		f.Year = y
	}
	// 默认 500 条（一个省全年的场次在这个量级）。非法值保持默认，
	// 不能退化成「不限量」把整表吐出去。
	f.Limit = 500
	if s := strings.TrimSpace(r.URL.Query().Get("limit")); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			f.Limit = n
		}
	}
	return f
}

// handleRacesSummary 返回省→市→区场次树 + 同步状态，地图页一次取回。
func handleRacesSummary(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sum, err := store.RaceSummary(db, raceFilterFromQuery(r))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "查询失败")
			return
		}
		writeJSON(w, http.StatusOK, sum)
	}
}

// handleRacesList 返回筛选后的赛事列表（日期倒序，默认最多 500 条）。
func handleRacesList(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list, err := store.ListRaceEvents(db, raceFilterFromQuery(r))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "查询失败")
			return
		}
		// 报名信息外挂（来源不同、覆盖率不满），挂不上就是没有，不影响主数据
		attachRaceRegistrations(db, list)
		writeJSON(w, http.StatusOK, list)
	}
}

// handleRacesRefresh 手动更新赛历。
func handleRacesRefresh(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := RefreshRaceCalendar(db)
		if err != nil {
			// 上游被挡/限流与本地写库失败要分开：前者重试有用，后者重试没用
			status := http.StatusBadGateway
			if errors.Is(err, ErrRefreshInProgress) {
				status = http.StatusConflict
			}
			writeError(w, status, strings.TrimPrefix(err.Error(), "races: "))
			return
		}
		// 手动刷新同样要带上报名数据。之前只有定时任务串联了这一步，
		// 点按钮的人只更新了赛历，窗口和价格一直是旧的 —— 而按钮写着「已更新」。
		// 同步跑但给短预算：上游被限流时整条链能挂 7 分钟，按钮不能转那么久。
		rctx, rcancel := context.WithTimeout(r.Context(), regHTTPBudget)
		defer rcancel()
		n, partial, rerr := refreshRaceRegistrations(rctx, db)
		res.Registrations = n
		if rerr != nil {
			res.RegNote = rerr.Error()
			log.Printf("赛历手动更新后的报名刷新失败: %v", rerr)
		} else if partial {
			// 部分结果要说明白：否则「配上 40 场报名」会被当成全量，
			// 而实际上还有比赛这轮没轮到。
			res.RegNote = fmt.Sprintf("上游响应慢，报名数据只更新了 %d 场，其余留到下次", n)
			log.Printf("报名刷新超预算，部分完成: %d 场", n)
		}
		writeJSON(w, http.StatusOK, res)
	}
}

// ---------------- 级别映射表（票 07）----------------

// RaceGradeRefreshResult 是一次「更新级别映射」的回执。
type RaceGradeRefreshResult struct {
	// Mapped 是映射表条数（归一后的赛事名个数）。
	Mapped int `json:"mapped"`
	// Applied 是本次给多少行**空级别**的赛历补上了级别。
	Applied int `json:"applied"`
	// FromYear / ToYear 是映射覆盖的年份区间，让用户知道它是拿哪几年推的。
	FromYear int   `json:"fromYear"`
	ToYear   int   `json:"toYear"`
	LastSync int64 `json:"lastSyncAt"`
}

// gradeRowsFromRaces 把赛历记录转成映射行。只留有级别的 ——
// 空级别不是信息，存进去只会让索引变大而不会多命中一场。
func gradeRowsFromRaces(list []races.Race) []store.RaceGradeMapModel {
	// 同一个归一名在往年里会出现好几次（2018 与 2019 的「金温江半程马拉松」），
	// 而映射表的 key 是唯一索引 —— 不去重整批写入直接失败（实测第一次跑真实
	// 上游就炸在 race_grade_map.key 上）。留**最近一年**的级别，与索引口径一致。
	byKey := make(map[string]int, len(list))
	out := make([]store.RaceGradeMapModel, 0, len(list))
	for _, r := range list {
		if r.Grade == "" {
			continue
		}
		key := zuicool.Normalize(r.Name)
		if key == "" {
			continue
		}
		row := store.RaceGradeMapModel{
			Key: key, Grade: r.Grade, Name: r.Name, City: r.City, Year: r.Year(),
		}
		if i, ok := byKey[key]; ok {
			if out[i].Year >= row.Year {
				continue
			}
			out[i] = row
			continue
		}
		byKey[key] = len(out)
		out = append(out, row)
	}
	return out
}

// rebuildRaceGradeMap 整表替换映射表并返回可直接查的索引。
func rebuildRaceGradeMap(db *gorm.DB, list []races.Race) (*zuicool.GradeIndex, error) {
	rows := gradeRowsFromRaces(list)
	if _, err := store.ReplaceRaceGradeMap(db, rows); err != nil {
		return nil, err
	}
	return gradeIndex(rows), nil
}

func gradeIndex(rows []store.RaceGradeMapModel) *zuicool.GradeIndex {
	in := make([]zuicool.GradeRow, 0, len(rows))
	for _, r := range rows {
		in = append(in, zuicool.GradeRow{Name: r.Name, Grade: r.Grade, City: r.City, Year: r.Year})
	}
	return zuicool.NewGradeIndex(in)
}

// loadGradeIndex 读库建索引。读不到就返回空索引 —— 级别是锦上添花，
// 不该因为映射缺失就让报名刷新整轮失败。
func loadGradeIndex(db *gorm.DB) *zuicool.GradeIndex {
	rows, err := store.ListRaceGradeMap(db)
	if err != nil {
		log.Printf("级别映射读取失败（本轮按无映射处理）: %v", err)
		return zuicool.NewGradeIndex(nil)
	}
	return gradeIndex(rows)
}

// applyGradeIndex 给**空级别**的补位行补上级别，返回补了几行。
//
// 只补 zuicool 来源的行：田协当年记录说这场没级别，那是现值，
// 拿往年记录把它改成 A 是覆盖上游，不是兜底缺失。
func applyGradeIndex(db *gorm.DB, idx *zuicool.GradeIndex) (int, error) {
	list, err := store.ListRaceEvents(db, store.RaceFilter{Limit: 2000})
	if err != nil {
		return 0, err
	}
	grades := make(map[string]string, 16)
	for _, e := range list {
		if e.Grade != "" || e.Source != store.RaceSourceZuicool {
			continue
		}
		if g, ok := idx.Lookup(e.Name, e.City); ok {
			grades[e.RaceID] = g
		}
	}
	return store.FillEmptyRaceGrades(db, grades)
}

// RefreshRaceGrades 重拉一次田协全量（含往年）重建级别映射，并把映射补到
// 现有空级别的补位行上。手动按钮走这里；定时/手动更新赛历时也会顺带重建
// （同一次抓取，不额外打上游）。
func RefreshRaceGrades(db *gorm.DB) (*RaceGradeRefreshResult, error) {
	if !raceRefreshMu.TryLock() {
		return nil, ErrRefreshInProgress
	}
	defer raceRefreshMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), raceRefreshTimeout)
	defer cancel()
	all, err := newRacesClient().ListAllYears(ctx)
	if err != nil {
		return nil, err
	}
	idx, err := rebuildRaceGradeMap(db, all)
	if err != nil {
		return nil, err
	}
	applied, err := applyGradeIndex(db, idx)
	if err != nil {
		return nil, err
	}
	res := &RaceGradeRefreshResult{Mapped: idx.Len(), Applied: applied, LastSync: time.Now().Unix()}
	for _, r := range all {
		y := r.Year()
		if y == 0 {
			continue
		}
		if res.FromYear == 0 || y < res.FromYear {
			res.FromYear = y
		}
		if y > res.ToYear {
			res.ToYear = y
		}
	}
	return res, nil
}

// handleRacesGrades 手动更新级别映射。
func handleRacesGrades(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := RefreshRaceGrades(db)
		if err != nil {
			status := http.StatusBadGateway
			if errors.Is(err, ErrRefreshInProgress) {
				status = http.StatusConflict
			}
			writeError(w, status, strings.TrimPrefix(err.Error(), "races: "))
			return
		}
		writeJSON(w, http.StatusOK, res)
	}
}
