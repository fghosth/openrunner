package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fghosth/openrunner/core/races"
	"github.com/fghosth/openrunner/server/store"
	"gorm.io/gorm"
)

// 报名数据接口测试：最酷一律 httptest 回放，绝不碰真实站点。

func regTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "reg.db"))
	if err != nil {
		t.Fatalf("建库: %v", err)
	}
	return db.Gorm()
}

func inDays(n int) string {
	return time.Now().AddDate(0, 0, n).Format("2006-01-02")
}

// 最酷列表页的比赛日是点分的（2026.12.08），不是 ISO 短横线 —— 假数据要像真的。
func dottedDays(n int) string {
	return time.Now().AddDate(0, 0, n).Format("2006.01.02")
}

func yearOf(date string) int {
	y, _ := strconv.Atoi(date[:4])
	return y
}

func seedRaces(t *testing.T, db *gorm.DB, rows ...store.RaceEventModel) {
	t.Helper()
	for i := range rows {
		rows[i].Year = yearOf(rows[i].Date)
		if err := db.Create(&rows[i]).Error; err != nil {
			t.Fatalf("塞赛事: %v", err)
		}
	}
}

// 一页两张卡片：一张能在田协库里配上，一张配不上（最酷代理的赛事本来就只是子集）。
func fakeZuicool(t *testing.T) *httptest.Server {
	t.Helper()
	card := func(id, title, date, reg string) string {
		return `<div class="event-body">
<a href="https://zuicool.com/event/` + id + `" class="event-a">` + title + `</a>
<div class="info"><p>` + date + ` &middot; 浙江 舟山市</p></div>
<span>` + reg + `</span><a class="status_bth">点此报名</a></div>`
	}
	detail := func(price string) string {
		return `<html><head><meta name="description" content="赛事规模10000人；2026年10月28日10:00至11月18日12:00开放报名"></head>
<body><h1><a href="https://zuicool.com/event/1">2026舟山群岛马拉松</a></h1>
<div class="pkgs-list"><div class="pkg2">
<h4 class="name">马拉松（42.195公里）</h4>
<div class="price">` + price + `</div>
<a href="https://reg.zuicool.com/34604/233355" class="reg-btn">一键报名</a>
</div></div></body></html>`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/events":
			fmt.Fprint(w, `<html>`+
				card("84480", "2026舟山群岛马拉松", dottedDays(20)+" 07:00", "报名截止：11-18 12:00")+
				card("99999", "某个我们库里没有的越野赛", dottedDays(30)+" 07:00", "报名截止：12-01 18:00")+
				`</html>`)
		case r.URL.Path == "/event/84480":
			fmt.Fprint(w, detail("170.00"))
		case r.URL.Path == "/event/99999":
			fmt.Fprint(w, detail("300.00"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRefreshRaceRegistrations_matchesAndStores(t *testing.T) {
	db := regTestDB(t)
	seedRaces(t, db,
		store.RaceEventModel{RaceID: "r-zhoushan", Name: "2026舟山群岛马拉松", Date: inDays(20), Province: "浙江"},
		store.RaceEventModel{RaceID: "r-other", Name: "2026某场没上架的马拉松", Date: inDays(40), Province: "江苏"},
	)
	srv := fakeZuicool(t)
	zuicoolBaseURL = srv.URL
	t.Cleanup(func() { zuicoolBaseURL = "" })

	n, err := RefreshRaceRegistrations(db)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("配上 %d 场，应为 1（最酷只代理子集）", n)
	}
	reg, err := store.RaceRegistrationsByRaceIDs(db, []string{"r-zhoushan", "r-other"})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reg["r-zhoushan"]
	if !ok {
		t.Fatalf("没配上舟山：%+v", reg)
	}
	if got.MinPrice != 170 {
		t.Errorf("起价 %v，应为 170", got.MinPrice)
	}
	if got.RegEnd != "2026-11-18T12:00:00" {
		t.Errorf("报名截止应取详情页的完整窗口，实际 %s", got.RegEnd)
	}
	if got.RegStart != "2026-10-28T10:00:00" {
		t.Errorf("报名开始 %s", got.RegStart)
	}
	if got.RegURL != "https://reg.zuicool.com/34604/233355" {
		t.Errorf("报名链接应指向还能报的组别表单，实际 %s", got.RegURL)
	}
	if _, bad := reg["r-other"]; bad {
		t.Error("没上架的比赛不该有报名信息")
	}
}

// 挂到列表上：配上的有 registration，没配上的字段缺席（前端据此走复制入口）。
func TestAttachRaceRegistrations(t *testing.T) {
	db := regTestDB(t)
	seedRaces(t, db,
		store.RaceEventModel{RaceID: "r-zhoushan", Name: "2026舟山群岛马拉松", Date: inDays(20)},
		store.RaceEventModel{RaceID: "r-other", Name: "2026某场没上架的马拉松", Date: inDays(40)},
	)
	srv := fakeZuicool(t)
	zuicoolBaseURL = srv.URL
	t.Cleanup(func() { zuicoolBaseURL = "" })
	if _, err := RefreshRaceRegistrations(db); err != nil {
		t.Fatal(err)
	}

	list, err := store.ListRaceEvents(db, store.RaceFilter{})
	if err != nil {
		t.Fatal(err)
	}
	attachRaceRegistrations(db, list)
	var hit, miss int
	for _, e := range list {
		switch e.RaceID {
		case "r-zhoushan":
			if e.Registration == nil {
				t.Error("舟山该挂上报名信息")
			} else if e.Registration.MinPrice != 170 {
				t.Errorf("挂上来的起价 %v", e.Registration.MinPrice)
			}
			hit++
		case "r-other":
			if e.Registration != nil {
				t.Error("没上架的比赛不该挂上报名信息")
			}
			miss++
		}
	}
	if hit != 1 || miss != 1 {
		t.Fatalf("列表内容不对：hit=%d miss=%d", hit, miss)
	}
}

// 一张都配不上时要清空旧数据 —— 否则会一直显示上周的截止日期。
func TestRefreshRaceRegistrations_clearsWhenNothingMatches(t *testing.T) {
	db := regTestDB(t)
	seedRaces(t, db, store.RaceEventModel{RaceID: "r-x", Name: "毫不相干的比赛", Date: inDays(20)})
	srv := fakeZuicool(t)
	zuicoolBaseURL = srv.URL
	t.Cleanup(func() { zuicoolBaseURL = "" })
	// 先塞一条旧的
	if _, err := store.ReplaceRaceRegistrations(db, []store.RaceRegistrationModel{
		{RaceID: "r-x", Source: "zuicool", RegEnd: "2020-01-01T00:00:00"},
	}); err != nil {
		t.Fatal(err)
	}
	n, err := RefreshRaceRegistrations(db)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("不该配上，实际 %d", n)
	}
	left, err := store.CountRaceRegistrations(db)
	if err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("旧数据没清掉，还剩 %d 条", left)
	}
}

// 「即将报名」的卡片给的是**报名开始**日，绝不能当截止显示 ——
// 那等于告诉用户「报名截止 11-22」而实际上 11-22 那天才刚开放。
func TestRefreshRaceRegistrations_startWindowIsNotDeadline(t *testing.T) {
	db := regTestDB(t)
	seedRaces(t, db, store.RaceEventModel{RaceID: "r-start", Name: "2027泉州石狮半程马拉松", Date: inDays(45)})
	card := `<div class="event-body">
<a href="https://zuicool.com/event/37017" class="event-a">2027泉州石狮半程马拉松</a>
<div class="info"><p>` + dottedDays(45) + ` 07:30 &middot; 福建 泉州市</p></div>
<span>报名开始：11-18 10:00</span><a class="status_bth">即将报名</a></div>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/events":
			fmt.Fprint(w, "<html>"+card+"</html>")
		case "/event/37017":
			// 详情页没有「开放报名」那句，只有价格
			fmt.Fprint(w, `<html><head><meta name="description" content="半程马拉松"></head>
<body><h1><a href="https://zuicool.com/event/37017">2027泉州石狮半程马拉松</a></h1>
<div class="pkgs-list"><div class="pkg2"><h4 class="name">半程马拉松</h4>
<div class="price">150.00</div><a href="https://reg.zuicool.com/37017/1" class="reg-btn">一键报名</a>
</div></div></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	zuicoolBaseURL = srv.URL
	t.Cleanup(func() { zuicoolBaseURL = "" })

	if _, err := RefreshRaceRegistrations(db); err != nil {
		t.Fatal(err)
	}
	got, err := store.RaceRegistrationsByRaceIDs(db, []string{"r-start"})
	if err != nil {
		t.Fatal(err)
	}
	reg := got["r-start"]
	if reg.RegEnd != "" {
		t.Errorf("报名开始日被当成截止了：RegEnd=%s", reg.RegEnd)
	}
	if reg.RegStart == "" {
		t.Error("报名开始日没落到 RegStart")
	}
	// 「即将报名」不该给直达报名表单 —— 那个表单还没开
	if reg.RegURL == "https://reg.zuicool.com/37017/1" {
		t.Error("还没开放报名就给了组别表单直达链接")
	}
}

// 详情页挂了不能静默：列表页的截止是真的，价格拿不到要能在日志里看出来。
func TestRefreshRaceRegistrations_detailFailureKeepsListWindow(t *testing.T) {
	db := regTestDB(t)
	seedRaces(t, db, store.RaceEventModel{RaceID: "r-zhoushan", Name: "2026舟山群岛马拉松", Date: inDays(20)})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/events" {
			fmt.Fprint(w, `<html><div class="event-body">
<a href="https://zuicool.com/event/84480" class="event-a">2026舟山群岛马拉松</a>
<div class="info"><p>`+dottedDays(20)+` 07:00 &middot; 浙江 舟山市</p></div>
<span>报名截止：11-18 12:00</span><a class="status_bth">点此报名</a></div></html>`)
			return
		}
		http.Error(w, "boom", http.StatusInternalServerError) // 详情页全挂
	}))
	defer srv.Close()
	zuicoolBaseURL = srv.URL
	t.Cleanup(func() { zuicoolBaseURL = "" })

	n, err := RefreshRaceRegistrations(db)
	if err != nil {
		t.Fatalf("详情页失败不该让整次刷新失败（列表数据是真的）：%v", err)
	}
	if n != 1 {
		t.Fatalf("写入 %d 条，应为 1", n)
	}
	got, _ := store.RaceRegistrationsByRaceIDs(db, []string{"r-zhoushan"})
	reg := got["r-zhoushan"]
	if reg.RegEnd != "2026-11-18T12:00:00" {
		t.Errorf("列表页的截止没兜住：RegEnd=%s", reg.RegEnd)
	}
	if reg.MinPrice != 0 {
		t.Errorf("详情页挂了还写出价格 %v，应为 0（前端据此不显示价格）", reg.MinPrice)
	}
}

// 预算用完时**已抓到的必须落库**。抓到了 40 场却因为第 41 场太慢就整批丢掉，
// 等于把已经确定的事实扔掉，比只更新一半更糟；同时必须如实标成部分结果。
func TestRefreshRaceRegistrations_partialOnBudgetExhausted(t *testing.T) {
	db := regTestDB(t)
	seedRaces(t, db,
		store.RaceEventModel{RaceID: "r-a", Name: "2026甲马拉松", Date: inDays(20)},
		store.RaceEventModel{RaceID: "r-b", Name: "2026乙马拉松", Date: inDays(21)},
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/events" {
			fmt.Fprint(w, `<html><div class="event-body">
<a href="https://zuicool.com/event/1" class="event-a">2026甲马拉松</a>
<div class="info"><p>`+dottedDays(20)+` 07:00 &middot; 浙江 甲市</p></div>
<span>报名截止：11-18 12:00</span><a class="status_bth">点此报名</a></div>
<div class="event-body">
<a href="https://zuicool.com/event/2" class="event-a">2026乙马拉松</a>
<div class="info"><p>`+dottedDays(21)+` 07:00 &middot; 江苏 乙市</p></div>
<span>报名截止：11-19 12:00</span><a class="status_bth">点此报名</a></div></html>`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/2") {
			time.Sleep(1500 * time.Millisecond) // 第二场慢到超出预算
			return
		}
		fmt.Fprint(w, `<html><h1><a href="https://zuicool.com/event/1">2026甲马拉松</a></h1>
<div class="pkg2"><h4 class="name">全程</h4><div class="price">180.00</div></div></html>`)
	}))
	defer srv.Close()
	zuicoolBaseURL = srv.URL
	t.Cleanup(func() { zuicoolBaseURL = "" })

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	n, partial, err := refreshRaceRegistrations(ctx, db)
	if err != nil {
		t.Fatalf("超预算不该当错误抛出：%v", err)
	}
	if !partial {
		t.Fatalf("必须标成部分结果，否则前端会把 1 场说成全量")
	}
	if n != 1 {
		t.Fatalf("已抓到的 %d 场应照常写入", n)
	}
	got, _ := store.RaceRegistrationsByRaceIDs(db, []string{"r-a", "r-b"})
	if got["r-a"].MinPrice != 180 {
		t.Errorf("第一场详情已抓到却没落库：%+v", got["r-a"])
	}
	if _, bad := got["r-b"]; bad {
		t.Errorf("第二场没抓到，不该有记录：%+v", got["r-b"])
	}
}

// ---------------- 空窗补位（票 06）----------------

// nextYearDate 是明年某一天，保证它落在「田协还没公布」的那一年。
func nextYearDate(md string) string {
	return fmt.Sprintf("%d-%s", time.Now().Year()+1, md)
}

// fakeZuicoolNextYear 播两张**明年**的卡片：一张公路全马（该补进赛历）、
// 一张越野（不该）。这就是跨年那几周的真实形态：田协一条明年比赛都没有，
// 而最酷已经挂着明年的报名页了。
func fakeZuicoolNextYear(t *testing.T) {
	t.Helper()
	dotted := strings.ReplaceAll(nextYearDate("01-10"), "-", ".")
	card := func(id, title, addr string) string {
		return `<div class="event-body">
<a href="https://zuicool.com/event/` + id + `" class="event-a">` + title + `</a>
<div class="info"><p>` + dotted + ` 07:00 &middot; ` + addr + `</p></div>
<span>报名截止：12-20 22:00</span><a class="status_bth">点此报名</a></div>`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/events":
			fmt.Fprint(w, `<html>`+
				card("70001", "2027测试山城马拉松", "重庆 南岸区 南滨路")+
				card("70002", "2027测试山野越野赛", "浙江 杭州市 西湖区")+
				`</html>`)
		case "/event/70001":
			fmt.Fprint(w, `<html><head><meta name="description" content="赛事规模26000人；2026年12月01日10:00至12月20日22:00开放报名"></head>
<body><h1><a href="https://zuicool.com/event/70001">2027测试山城马拉松</a></h1>
<div class="pkgs-list"><div class="pkg2"><h4 class="name">马拉松</h4>
<div class="price">200.00</div>
<a href="https://reg.zuicool.com/70001/1" class="reg-btn">一键报名</a></div></div></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := zuicoolBaseURL
	zuicoolBaseURL = srv.URL
	t.Cleanup(func() { zuicoolBaseURL = old })
}

// fakeRacesUpstreamNextYear 回放「当年 + 明年都有」的田协赛历：空窗结束的样子。
func fakeRacesUpstreamNextYear(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"success":true,"data":{"pageNo":1,"pageCount":1,"results":[
			{"raceId":1,"raceName":"广州马拉松","raceGrade":"A","raceTime":"%s","raceAddress":"广东省/广州市/天河区","raceItem":"[\"全程\"]","raceScale":null},
			{"raceId":2,"raceName":"2027明年马拉松","raceGrade":"A","raceTime":"%s","raceAddress":"重庆市/重庆市/南岸区","raceItem":"[\"全程\"]","raceScale":null}]}}`,
			raceDate("12-01"), nextYearDate("01-10"))
	}))
	t.Cleanup(srv.Close)
	old := racesBaseURL
	racesBaseURL = srv.URL
	t.Cleanup(func() { racesBaseURL = old })
}

func listRaceRows(t *testing.T, db *store.DB) map[string]store.RaceEventModel {
	t.Helper()
	all, err := store.ListRaceEvents(db.Gorm(), store.RaceFilter{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]store.RaceEventModel, len(all))
	for _, r := range all {
		out[r.RaceID] = r
	}
	return out
}

// 空窗补位的完整一轮：田协缺明年 → 最酷补上；田协公布明年 → 补位整批撤掉。
func TestRaceCalendarGapFillFromZuicool(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)
	fakeRacesUpstream(t, nil, false) // 田协：只有当年
	fakeZuicoolNextYear(t)           // 最酷：明年已经在收报名

	if w := do(h, http.MethodPost, "/api/races/refresh", token, ""); w.Code != http.StatusOK {
		t.Fatalf("刷新失败: %d %s", w.Code, w.Body.String())
	}

	rows := listRaceRows(t, db)
	gap, ok := rows["zc:70001"]
	if !ok {
		t.Fatalf("空窗年份的公路赛该补进赛历，实际 %+v", rows)
	}
	// 省名必须是 GeoJSON 的全名，否则地图上那块地点不亮
	if gap.Province != "重庆市" || gap.City != "重庆市" || gap.District != "南岸区" {
		t.Errorf("省市区归一不对: %+v", gap)
	}
	if gap.Categories != "full" {
		t.Errorf("项目该是全马，实际 %q", gap.Categories)
	}
	if gap.Source != store.RaceSourceZuicool {
		t.Errorf("来源该标成 zuicool，实际 %q", gap.Source)
	}
	if _, bad := rows["zc:70002"]; bad {
		t.Error("越野赛不该进马拉松赛历")
	}
	// 补位的意义就在于带着窗口和价格
	regs, err := store.RaceRegistrationsByRaceIDs(db.Gorm(), []string{"zc:70001"})
	if err != nil {
		t.Fatal(err)
	}
	reg, has := regs["zc:70001"]
	if !has {
		t.Fatal("补位场次该挂着报名信息，否则补它干嘛")
	}
	if reg.MinPrice != 200 || reg.RegEnd == "" {
		t.Errorf("报名窗口/价格没拿到: %+v", reg)
	}
	// 田协那 3 场该原样留着
	if n := len(rows); n != 4 {
		t.Errorf("应 3 场田协 + 1 场补位，实际 %d 场", n)
	}
	m, err := store.GetRaceCalendarMeta(db.Gorm())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.Note, "补 1 场") || !strings.Contains(m.Note, "田协") {
		t.Errorf("同步说明要讲清这些是补的、不是田协确认的，实际 %q", m.Note)
	}

	// 田协公布次年目录：空窗结束，补位必须整批撤掉，不能留两份同一场比赛
	fakeRacesUpstreamNextYear(t)
	if w := do(h, http.MethodPost, "/api/races/refresh", token, ""); w.Code != http.StatusOK {
		t.Fatalf("空窗结束后刷新失败: %d %s", w.Code, w.Body.String())
	}
	rows = listRaceRows(t, db)
	if _, bad := rows["zc:70001"]; bad {
		t.Error("田协已公布明年赛历，补位行该撤掉")
	}
	if _, ok := rows["2"]; !ok {
		t.Errorf("田协的明年那场该在，实际 %+v", rows)
	}
	if m, _ = store.GetRaceCalendarMeta(db.Gorm()); m.Note != "" {
		t.Errorf("空窗结束后说明该清空，实际 %q", m.Note)
	}
}

// 已经配到田协宿主的卡片不能再补一份，否则同一场比赛在赛历里出现两次。
func TestRaceCalendarGapFillSkipsMatchedEntries(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)
	fakeRacesUpstreamNextYear(t) // 明年那场田协已经有了
	fakeZuicoolNextYear(t)       // 最酷也有（标题不同但同日，会被配上）

	if w := do(h, http.MethodPost, "/api/races/refresh", token, ""); w.Code != http.StatusOK {
		t.Fatalf("刷新失败: %d %s", w.Code, w.Body.String())
	}
	rows := listRaceRows(t, db)
	if _, bad := rows["zc:70001"]; bad {
		t.Errorf("田协已有同年赛历，不该再补位: %+v", rows)
	}
	if m, _ := store.GetRaceCalendarMeta(db.Gorm()); m.Note != "" {
		t.Errorf("没有空窗就不该有补位说明，实际 %q", m.Note)
	}
}

// ---------------- 级别映射（票 07）----------------

// fakeRacesUpstreamWithHistory 回放「当年 + 往年」的田协赛历。
// 往年的 raceGrade 就是级别映射的来源，而往年那些行**不该**进赛历（KeepYear 滤掉）。
func fakeRacesUpstreamWithHistory(t *testing.T) {
	t.Helper()
	lastYear := time.Now().Year() - 1
	row := func(id, name, date, addr, grade string) string {
		return fmt.Sprintf(`{"raceId":%s,"raceName":%q,"raceGrade":%q,"raceTime":%q,`+
			`"raceAddress":%q,"raceItem":"[\"全程\"]","raceScale":null}`, id, name, grade, date, addr)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"success":true,"data":{"pageNo":1,"pageCount":1,"results":[%s,%s,%s,%s]}}`,
			row("1", "广州马拉松", raceDate("12-01"), "广东省/广州市/天河区", "A"),
			row("2", "当年没级别的赛", raceDate("11-01"), "江苏省/南京市/", ""),
			row("3", fmt.Sprintf("%d测试山城马拉松", lastYear), fmt.Sprintf("%d-03-01", lastYear), "重庆市/重庆市/南岸区", "A"),
			row("4", fmt.Sprintf("%d某场往年赛", lastYear), fmt.Sprintf("%d-04-01", lastYear), "江苏省/南京市/", "B"))
	}))
	t.Cleanup(srv.Close)
	old := racesBaseURL
	racesBaseURL = srv.URL
	t.Cleanup(func() { racesBaseURL = old })
}

// 补位行在**创建时**就该带上级别：田协往年记录里查得到同名同市的比赛。
func TestRaceCalendarGradeMapFillsGapRows(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)
	fakeRacesUpstreamWithHistory(t)
	fakeZuicoolNextYear(t) // 明年「2027测试山城马拉松」，重庆市

	if w := do(h, http.MethodPost, "/api/races/refresh", token, ""); w.Code != http.StatusOK {
		t.Fatalf("刷新失败: %d %s", w.Code, w.Body.String())
	}
	rows := listRaceRows(t, db)
	gap, ok := rows["zc:70001"]
	if !ok {
		t.Fatalf("补位行没生成: %+v", rows)
	}
	if gap.Grade != "A" {
		t.Errorf("补位行该从往年映射拿到级别，实际 %q", gap.Grade)
	}
	// 田协当年说这场没级别 —— 那是现值，不能拿往年记录覆盖
	if r := rows["2"]; r.Grade != "" {
		t.Errorf("田协自己的空级别不该被往年映射改掉，实际 %q", r.Grade)
	}
	// 往年行只进映射表，不进赛历
	if _, bad := rows["3"]; bad {
		t.Error("往年的比赛不该进赛历（KeepYear 没生效）")
	}
	m, err := store.ListRaceGradeMap(db.Gorm())
	if err != nil {
		t.Fatal(err)
	}
	if len(m) == 0 {
		t.Error("级别映射表没落库，手动更新与下轮补位都没得用")
	}
}

// 手动按钮：重拉映射并把级别补到**已经存在**的空级别补位行上。
func TestRefreshRaceGradesFillsExistingGapRows(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)
	// 模拟「映射表还没建起来时就补进来的那场」
	seedRaces(t, db.Gorm(), store.RaceEventModel{
		RaceID: "zc:70001", Name: "2027测试山城马拉松", Date: nextYearDate("01-10"),
		Province: "重庆市", City: "重庆市", District: "南岸区", Categories: "full",
		Source: store.RaceSourceZuicool,
	})
	fakeRacesUpstreamWithHistory(t)

	w := do(h, http.MethodPost, "/api/races/grades", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("手动更新级别映射失败: %d %s", w.Code, w.Body.String())
	}
	var res struct {
		Mapped   int `json:"mapped"`
		Applied  int `json:"applied"`
		FromYear int `json:"fromYear"`
		ToYear   int `json:"toYear"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Mapped == 0 || res.Applied != 1 {
		t.Errorf("回执不对: %+v", res)
	}
	if res.FromYear == 0 || res.ToYear < res.FromYear {
		t.Errorf("年份区间没给: %+v", res)
	}
	if got := listRaceRows(t, db)["zc:70001"]; got.Grade != "A" {
		t.Errorf("补位行该被补上级别，实际 %q", got.Grade)
	}
	// 再点一次不该重复计数（已经有级别的行不再动）
	w2 := do(h, http.MethodPost, "/api/races/grades", token, "")
	var res2 struct {
		Applied int `json:"applied"`
	}
	_ = json.Unmarshal(w2.Body.Bytes(), &res2)
	if res2.Applied != 0 {
		t.Errorf("第二次没有空级别可补，applied 应为 0，实际 %d", res2.Applied)
	}
}

// 同一个归一名在往年里年年都出现（2018 与 2019 的「金温江半程马拉松」），
// 而映射表的 key 是唯一索引 —— 不去重整批写入直接炸。
// 这条是第一次跑真实上游炸出来的，不是想到的。
func TestGradeRowsFromRacesDedupsByLatestYear(t *testing.T) {
	list := []races.Race{
		{Name: "2018金温江半程马拉松", Grade: "B", City: "成都市", Date: "2018-03-01"},
		{Name: "2019金温江半程马拉松", Grade: "A", City: "成都市", Date: "2019-03-01"},
		{Name: "2026没级别的赛", Grade: "", City: "甲市", Date: "2026-03-01"},
		{Name: "2026另一场有级别的赛", Grade: "A", City: "甲市", Date: "2026-04-01"},
	}
	rows := gradeRowsFromRaces(list)
	if len(rows) != 2 {
		t.Fatalf("应按归一名去重成 2 条，实际 %d: %+v", len(rows), rows)
	}
	for _, r := range rows {
		if r.Name == "2018金温江半程马拉松" {
			t.Errorf("该留最近一年的级别，实际留了 %+v", r)
		}
	}
	// 落库也不能炸（唯一索引就在这一步生效）
	_, db := newTestServer(t)
	if n, err := store.ReplaceRaceGradeMap(db.Gorm(), rows); err != nil || n != 2 {
		t.Errorf("映射落库 n=%d err=%v", n, err)
	}
}
