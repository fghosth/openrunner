package api

// 报名数据（最酷）的刷新与挂载。
//
// 为什么需要它：田协赛历只有比赛本身，**没有报名窗口、没有价格**。
// 最酷是官方报名渠道之一，页面上这两样是明文，所以能补上——但只能补上它代理的那部分，
// 大田协赛常在数字心动/马拉马拉上架，这里就是空的。空的处理见前端：
// 不显示假数字，退到「复制赛事名去官方渠道」。
//
// 抓取顺序刻意是「先列表、匹配上了才抓详情」：详情页是一页一个请求，
// 全量抓几百页既慢又没礼貌，而没匹配上的详情页对我们毫无用处。

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/fghosth/openrunner/core/races"
	"github.com/fghosth/openrunner/core/zuicool"
	"github.com/fghosth/openrunner/server/store"
	"gorm.io/gorm"
)

// zuicoolBaseURL 可被测试覆盖（指向 httptest）。生产为空 → 用 core 侧默认地址。
var zuicoolBaseURL = ""

func newZuicoolClient() *zuicool.Client {
	c := zuicool.NewClient()
	if zuicoolBaseURL != "" {
		c.BaseURL = zuicoolBaseURL
	}
	return c
}

// matchMinRatio 是标题相似度阈值。宁缺毋假：配错会把用户骗到另一场比赛的报名页去。
const matchMinRatio = 0.75

// detailFetchLimit 是一次刷新最多抓多少个详情页。
// 匹配上的场次本来就少，这个上限只在上游异常时兜底，避免无界抓取。
const detailFetchLimit = 150

// detailInterval 是详情页之间的间隔。批量抓别人的页面要留余地，
// 单用户自托管的应用没有理由把人家打出流量尖峰。
const detailInterval = 200 * time.Millisecond

const regRefreshTimeout = 5 * time.Minute

// regHTTPBudget 是**手动刷新**给报名这一步的时间预算。
//
// 后台调度可以慢慢跑（5 分钟无所谓），手动刷新是用户点着等结果的，
// 不能跟着上游一起拖：实测最酷被限流时单页就能卡 30s，整条链能挂到 7 分钟，
// 按钮转圈转到人以为页面死了。超预算就交付已经抓到的那部分（见 partial）。
const regHTTPBudget = 90 * time.Second

var regRefreshMu sync.Mutex

// RefreshRaceRegistrations 拉最酷的报名数据，配上 race_id 后整表替换。
//
// 返回配上并写入的条数。一条都没配上**不算错误**（最酷本来就不代理全部赛事），
// 但解析器整体失灵会由 zuicool.ErrNoCards 冒出来，不会被当成「今天没比赛在报」。
func RefreshRaceRegistrations(db *gorm.DB) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), regRefreshTimeout)
	defer cancel()
	n, _, err := refreshRaceRegistrations(ctx, db)
	return n, err
}

// refreshRaceRegistrations 在 ctx 的预算内跑一次。
//
// 第二个返回值 partial 表示「预算用完了，只抓完一部分」。此时**仍然把已抓到的写库**：
// 抓到了 40 场却因为第 41 场太慢就整批丢掉，等于把已经确定的事实扔掉，
// 比只更新一半更糟。调用方要如实告诉用户这是部分结果。
func refreshRaceRegistrations(ctx context.Context, db *gorm.DB) (int, bool, error) {
	if !regRefreshMu.TryLock() {
		return 0, false, fmt.Errorf("%w（报名数据）", ErrRefreshInProgress)
	}
	defer regRefreshMu.Unlock()

	entries, err := newZuicoolClient().List(ctx)
	if err != nil {
		return 0, false, err
	}
	// 只对还没开始的比赛配报名：过去的比赛不需要报名信息
	var targets []zuicool.MatchTarget
	today := time.Now().Format("2006-01-02")
	all, err := store.ListRaceEvents(db, store.RaceFilter{Limit: 2000})
	if err != nil {
		return 0, false, err
	}
	for _, e := range all {
		if e.Date >= today {
			targets = append(targets, zuicool.MatchTarget{RaceID: e.RaceID, Name: e.Name, Date: e.Date})
		}
	}
	matched := zuicool.MatchList(entries, targets, matchMinRatio)
	// 空窗补位（票 06）：田协那一版赛历里**完全没有**的那一年，把最酷该年的公路赛
	// 直接收成赛历行，并当成「自己配自己」塞进同一批详情页抓取 ——
	// 窗口和价格本来就是同一次 Detail 拿到的，分两趟抓等于多打一遍上游。
	gap := gapCalendarRows(entries, all, today, loadGradeIndex(db))
	for id, row := range gap {
		if _, ok := matched[id]; ok {
			delete(gap, id) // 已经配到田协宿主的，不再补一份重复的
			continue
		}
		matched[id] = row.RaceID
	}
	if len(matched) == 0 {
		// 一张都没配上：清掉旧数据，否则会一直显示上周的截止日期
		if _, err := store.ReplaceRaceRegistrations(db, nil); err != nil {
			return 0, false, err
		}
		// 补位行一起清：空窗结束了（或最酷这轮什么都没配到）不能留着去年的补位
		if _, err := store.ReplaceRaceEventsFromSource(db, store.RaceSourceZuicool, nil); err != nil {
			return 0, false, err
		}
		return 0, false, nil
	}

	rows := make([]store.RaceRegistrationModel, 0, len(matched))
	gapRows := make([]store.RaceEventModel, 0, len(gap))
	partial := false
	n := 0
	for _, c := range entries {
		raceID, ok := matched[c.ID]
		if !ok {
			continue
		}
		if n >= detailFetchLimit {
			break
		}
		n++
		if n > 1 {
			time.Sleep(detailInterval)
		}
		ev, err := newZuicoolClient().Detail(ctx, c.ID)
		if err != nil && ctx.Err() != nil {
			// 预算用完了。已抓到的照写（见函数注释），只是要如实标成部分结果。
			partial = true
			break
		}
		// 列表页的窗口先兜底，详情页拿到就覆盖。**RegKind 决定它落在哪一边**：
		// 「报名开始：11-22」的卡片把 11-22 当截止显示，就是告诉用户一件他做不到的事。
		reg := store.RaceRegistrationModel{
			RaceID:    raceID,
			Source:    "zuicool",
			SourceID:  c.ID,
			RegURL:    c.URL, // 默认给赛事页；确认能报了才换成组别表单
			FetchedAt: time.Now().Unix(),
		}
		if c.RegKind == "end" {
			reg.RegEnd = c.RegAt
		} else {
			reg.RegStart = c.RegAt
		}
		if err != nil {
			// 详情页抓不到不等于没有报名：列表页的窗口是真的，只是拿不到价格。
			// **必须记日志** —— 静默退回会让「全都缺价格」看起来像正常现象。
			// 但「最酷上这场没挂组别」是正常数据形态（实测 51 场里 20 场如此），
			// 和真的抓失败分开记，否则每轮 20 条假警报会把真故障埋掉。
			if errors.Is(err, zuicool.ErrNoPackages) {
				log.Printf("报名详情：%s(%s) 最酷没挂组别与窗口，沿用列表页窗口", c.Title, c.ID)
			} else {
				log.Printf("报名详情失败 %s(%s): %v", c.Title, c.ID, err)
			}
		} else {
			if ev.RegEnd != "" {
				reg.RegEnd = ev.RegEnd
				reg.RegStart = ev.RegStart // 详情页给了完整窗口，列表页那份就作废
			}
			reg.MinPrice = ev.MinPrice
			// 只有真的在报名中才给直达表单；「即将报名」给表单会把人送到一个还没开的页
			if c.Status == zuicool.StatusOpen {
				for _, p := range ev.Packages {
					if p.Open && p.RegURL != "" {
						reg.RegURL = p.RegURL
						break
					}
				}
			}
		}
		// 补位卡片**真的被抓过**才落成赛历行：超预算 break 掉的那些留在 gap 里
		// 但没进 gapRows，下一轮会重来，不会出现「赛历里有这场、报名数据却没有」。
		if cr, ok := gap[c.ID]; ok {
			gapRows = append(gapRows, cr)
		}
		rows = append(rows, reg)
	}
	if _, err := store.ReplaceRaceRegistrations(db, rows); err != nil {
		return 0, false, err
	}
	// 补位行按来源分区替换：**每次都调**，哪怕这轮一场都没补。
	// 田协公布次年目录之后 gap 会变空，靠这次调用把上一轮的补位撤掉。
	if _, err := store.ReplaceRaceEventsFromSource(db, store.RaceSourceZuicool, gapRows); err != nil {
		return len(rows), partial, err
	}
	if len(gapRows) > 0 {
		setGapFillNote(db, gapRows)
	}
	return len(rows), partial, nil
}

// refreshRaceRegistrationsLogged 是调度/串联用的日志包装。
func refreshRaceRegistrationsLogged(db *gorm.DB, why string) {
	n, err := RefreshRaceRegistrations(db)
	if err != nil {
		log.Printf("报名数据%s失败: %v", why, err)
		return
	}
	log.Printf("报名数据%s完成：配上 %d 场", why, n)
}

// gapCalendarRows 挑出「田协这一版赛历里完全没有的那一年」的最酷卡片，收成赛历行。
//
// 判据按**整年**而不是按场次：田协公布目录是一次性的，一年要么有要么没有。
// 按场次判会让同一年的赛历在两次刷新之间反复变脸 —— 今天补 18 场，
// 田协先挂出 3 场就只剩 15 场补位，下周又变回来。
//
// source 为空的存量行按田协理解（加这一列之前库里只有田协）。
func gapCalendarRows(entries []zuicool.ListEntry, calendar []store.RaceEventModel, today string, idx *zuicool.GradeIndex) map[string]store.RaceEventModel {
	have := make(map[int]bool, 2)
	for _, e := range calendar {
		if e.Source == store.RaceSourceZuicool {
			continue
		}
		if y := yearOfDate(e.Date); y > 0 {
			have[y] = true
		}
	}
	out := make(map[string]store.RaceEventModel, 16)
	for _, c := range entries {
		if c.Date < today || have[yearOfDate(c.Date)] {
			continue
		}
		cr, ok := zuicool.ToCalendar(c)
		if !ok {
			continue
		}
		out[c.ID] = store.RaceEventModel{
			RaceID:     cr.ID,
			Name:       cr.Name,
			Date:       cr.Date,
			Year:       yearOfDate(cr.Date),
			Province:   cr.Province,
			City:       cr.City,
			District:   cr.District,
			Categories: races.JoinCategories(cr.Categories),
			Source:     store.RaceSourceZuicool,
			// 级别来自田协**往年**记录的映射（票 07）：最酷不发布认证级别，
			// 而 A/B/C 逐年基本不变。查不到就留空，前端显示「未标注」。
			Grade: gradeOf(idx, cr),
		}
	}
	return out
}

// gradeOf 查一条补位赛事的田协级别。查不到返回空串（前端显示「未标注」），
// 绝不猜一个 A 上去 —— 级别徽章看起来和田协确认过的一模一样。
func gradeOf(idx *zuicool.GradeIndex, cr zuicool.CalendarRace) string {
	if g, ok := idx.Lookup(cr.Name, cr.City); ok {
		return g
	}
	return ""
}

func yearOfDate(date string) int {
	if len(date) < 4 {
		return 0
	}
	y, err := strconv.Atoi(date[:4])
	if err != nil {
		return 0
	}
	return y
}

// setGapFillNote 把「补位中」写进同步状态，盖掉那条「已沿用上次数据」。
// 补位是正常状态不是故障，所以走 note 不走 lastError（与票 05 同一套口径）。
func setGapFillNote(db *gorm.DB, gapRows []store.RaceEventModel) {
	seen := make(map[int]bool, 2)
	years := make([]int, 0, 2)
	for _, r := range gapRows {
		if !seen[r.Year] {
			seen[r.Year] = true
			years = append(years, r.Year)
		}
	}
	sort.Ints(years)
	meta, err := store.GetRaceCalendarMeta(db)
	if err != nil {
		return
	}
	_ = store.SaveRaceCalendarMeta(db, meta.LastSyncAt, meta.Total, meta.LastError,
		calendarGapFillNote(years, len(gapRows)))
}

// attachRaceRegistrations 把报名信息挂到列表上（一次 IN 查询，不是 N+1）。
func attachRaceRegistrations(db *gorm.DB, list []store.RaceEventModel) {
	ids := make([]string, 0, len(list))
	for _, e := range list {
		ids = append(ids, e.RaceID)
	}
	reg, err := store.RaceRegistrationsByRaceIDs(db, ids)
	if err != nil {
		// 挂不上不影响主数据能看，退化成「没有报名信息」即可
		log.Printf("读取报名信息失败: %v", err)
		return
	}
	for i := range list {
		if r, ok := reg[list[i].RaceID]; ok {
			p := r
			list[i].Registration = &p
		}
	}
}
