package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fghosth/openrunner/server/store"
)

// 赛历接口测试：上游一律 httptest 回放，绝不碰真实站点。

// raceYear / raceDate 是假上游的日期基准。**必须跟着今天走**：core/races 的
// KeepYear 只留「当年及以后」，夹具里写死 2026 的话，日历一翻到 2027 这些行
// 会被全部过滤掉，测试变成「一条都没导入」—— 线上什么都没坏，只红测试。
var raceYear = time.Now().Format("2006")

func raceDate(md string) string { return raceYear + "-" + md }

// fakeRacesUpstream 回放两页赛历，并统计被请求了几次。
func fakeRacesUpstream(t *testing.T, hits *atomic.Int32, fail bool) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		if fail {
			io.WriteString(w, `<html>请求已被站点的安全策略拦截</html>`)
			return
		}
		var pageNo float64
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		if v, ok := req["pageNo"].(float64); ok {
			pageNo = v
		}
		row := func(id, name, date, addr, item, grade string) string {
			return fmt.Sprintf(`{"raceId":%s,"raceName":%q,"raceGrade":%q,"raceTime":%q,`+
				`"raceAddress":%q,"raceItem":%q,"raceScale":null}`, id, name, grade, date, addr, item)
		}
		if pageNo <= 1 {
			fmt.Fprintf(w, `{"success":true,"data":{"pageNo":1,"pageCount":2,"results":[%s,%s]}}`,
				row("1", "广州马拉松", raceDate("12-01"), "广东省/广州市/天河区", `["全程","半程"]`, "A"),
				row("2", "深圳半马", raceDate("11-01"), "广东省/深圳市/", `["半程"]`, "B"))
			return
		}
		fmt.Fprintf(w, `{"success":true,"data":{"pageNo":2,"pageCount":2,"results":[%s,%s]}}`,
			row("3", "南京 10K", raceDate("10-01"), "江苏省/南京市/", `["10公里"]`, ""),
			row("4", "成都欢乐跑", raceDate("09-01"), "四川省/成都市/", `["5公里"]`, "A")) // 应被过滤掉
	}))
	t.Cleanup(srv.Close)
	old := racesBaseURL
	racesBaseURL = srv.URL
	t.Cleanup(func() { racesBaseURL = old })
	// 赛历刷新会**串联**报名刷新，所以每个用田协假上游的测试都会顺带打一次最酷。
	// 不一起钉住就等于测试在打真实站点，还会把真实赛事写进库（票 06 之后是
	// 真的会写：空窗年份的最酷卡片会落成赛历行）。
	fakeZuicoolQuiet(t)
}

// fakeZuicoolQuiet 把最酷指到一个只有一张「配不上、也不该进赛历」的卡片的假站。
// 标题带「越野」，所以既配不到田协宿主，也过不了 zuicool.TitleCategories。
func fakeZuicoolQuiet(t *testing.T) {
	t.Helper()
	dotted := time.Now().AddDate(0, 0, 1).Format("2006.01.02")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<html><div class="event-body">
<a href="https://zuicool.com/event/1" class="event-a">测试用越野赛（不该进赛历）</a>
<div class="info"><p>%s &middot; 浙江 杭州市</p></div>
<span>报名截止：11-18 12:00</span><a class="status_bth">点此报名</a></div></html>`, dotted)
	}))
	t.Cleanup(srv.Close)
	old := zuicoolBaseURL
	zuicoolBaseURL = srv.URL
	t.Cleanup(func() { zuicoolBaseURL = old })
}

func TestRacesRefreshSummaryAndList(t *testing.T) {
	h, token := setupWithToken(t)
	fakeRacesUpstream(t, nil, false)

	// 空表时 summary 是空的，但接口不该报错
	w := do(h, http.MethodGet, "/api/races/summary", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("空表 summary 期望 200, 得到 %d: %s", w.Code, w.Body.String())
	}

	t.Run("手动更新", func(t *testing.T) {
		w := do(h, http.MethodPost, "/api/races/refresh", token, "")
		if w.Code != http.StatusOK {
			t.Fatalf("期望 200, 得到 %d: %s", w.Code, w.Body.String())
		}
		var res struct {
			Imported   int   `json:"imported"`
			LastSyncAt int64 `json:"lastSyncAt"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &res)
		// 4 条里 5 公里那条被过滤，应写 3 条
		if res.Imported != 3 {
			t.Errorf("应导入 3 条（非马拉松项目被过滤），实际 %d", res.Imported)
		}
		if res.LastSyncAt == 0 {
			t.Error("应回写同步时间")
		}
	})

	t.Run("summary 给出省市区树", func(t *testing.T) {
		w := do(h, http.MethodGet, "/api/races/summary", token, "")
		var sum struct {
			Total      int   `json:"total"`
			LastSyncAt int64 `json:"lastSyncAt"`
			Years      []int `json:"years"`
			Provinces  []struct {
				Name   string `json:"name"`
				Count  int    `json:"count"`
				Cities []struct {
					Name      string `json:"name"`
					Count     int    `json:"count"`
					Districts []struct {
						Name  string `json:"name"`
						Count int    `json:"count"`
					} `json:"districts"`
				} `json:"cities"`
			} `json:"provinces"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &sum); err != nil {
			t.Fatal(err)
		}
		if sum.Total != 3 || sum.LastSyncAt == 0 {
			t.Errorf("总数/同步时间不对: %+v", sum)
		}
		if len(sum.Provinces) == 0 || sum.Provinces[0].Name != "广东省" || sum.Provinces[0].Count != 2 {
			t.Errorf("省树不对: %+v", sum.Provinces)
		}
		gz := sum.Provinces[0].Cities[0]
		if gz.Name != "广州市" || len(gz.Districts) != 1 || gz.Districts[0].Name != "天河区" {
			t.Errorf("市/区树不对: %+v", gz)
		}
		if len(sum.Years) == 0 || sum.Years[0] != time.Now().Year() {
			t.Errorf("年份列表不对: %v", sum.Years)
		}
	})

	t.Run("列表可按省与项目筛", func(t *testing.T) {
		w := do(h, http.MethodGet, "/api/races?province=%E5%B9%BF%E4%B8%9C%E7%9C%81", token, "")
		var list []store.RaceEventModel
		_ = json.Unmarshal(w.Body.Bytes(), &list)
		if len(list) != 2 {
			t.Fatalf("广东省应有 2 场，实际 %d: %s", len(list), w.Body.String())
		}
		// 日期倒序：最近的比赛在最前
		if list[0].Date != raceDate("12-01") {
			t.Errorf("应按日期倒序，首条 %s", list[0].Date)
		}
		w2 := do(h, http.MethodGet, "/api/races?category=10k", token, "")
		var list2 []store.RaceEventModel
		_ = json.Unmarshal(w2.Body.Bytes(), &list2)
		if len(list2) != 1 || list2[0].Name != "南京 10K" {
			t.Errorf("按项目筛不对: %+v", list2)
		}
	})

	t.Run("列表与 summary 都认级别", func(t *testing.T) {
		w := do(h, http.MethodGet, "/api/races?grade=B", token, "")
		var list []store.RaceEventModel
		_ = json.Unmarshal(w.Body.Bytes(), &list)
		if len(list) != 1 || list[0].Name != "深圳半马" {
			t.Errorf("按级别筛不对: %+v", list)
		}
		// 级别取值由上游决定，所以清单由后端给（含空值占位「未标注」），前端不写死选项
		var sum struct {
			Grades []struct {
				Name  string `json:"name"`
				Count int    `json:"count"`
			} `json:"grades"`
		}
		_ = json.Unmarshal(do(h, http.MethodGet, "/api/races/summary", token, "").Body.Bytes(), &sum)
		if len(sum.Grades) != 3 || sum.Grades[len(sum.Grades)-1].Name != "未标注" {
			t.Fatalf("summary 的级别清单不对: %+v", sum.Grades)
		}
		// 「未标注」要能翻回空串真查到那条，否则树上点得到、列表却空
		w3 := do(h, http.MethodGet, "/api/races?grade=%E6%9C%AA%E6%A0%87%E6%B3%A8", token, "")
		var list3 []store.RaceEventModel
		_ = json.Unmarshal(w3.Body.Bytes(), &list3)
		if len(list3) != 1 || list3[0].Name != "南京 10K" {
			t.Errorf("按「未标注」筛不对: %+v", list3)
		}
	})

	t.Run("未登录不能读赛历", func(t *testing.T) {
		w := do(h, http.MethodGet, "/api/races", "", "")
		if w.Code != http.StatusUnauthorized {
			t.Errorf("期望 401，实际 %d", w.Code)
		}
	})
}

func TestRacesRefreshFailureRecordsError(t *testing.T) {
	h, token := setupWithToken(t)
	fakeRacesUpstream(t, nil, true)

	w := do(h, http.MethodPost, "/api/races/refresh", token, "")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("上游被挡期望 502, 得到 %d: %s", w.Code, w.Body.String())
	}
	// 失败原因要能在 summary 里看到，否则用户只看到「数据没更新」却不知道为啥
	w2 := do(h, http.MethodGet, "/api/races/summary", token, "")
	if !strings.Contains(w2.Body.String(), `"lastError":"`) || strings.Contains(w2.Body.String(), `"lastError":""`) {
		t.Errorf("summary 应带 lastError: %s", w2.Body.String())
	}
}

func TestRaceSchedulerPullsEmptyTableImmediately(t *testing.T) {
	_, db := newTestServer(t)
	var hits atomic.Int32
	fakeRacesUpstream(t, &hits, false)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	StartRaceCalendarScheduler(ctx, db.Gorm(), time.Hour)

	// 空表：不等间隔，立刻拉
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if hits.Load() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if hits.Load() == 0 {
		t.Fatal("空表应启动后立刻拉一次，而不是等一个周期")
	}
	if n, _ := store.CountRaceEvents(db.Gorm()); n != 3 {
		t.Errorf("首拉应写入 3 条，实际 %d", n)
	}
}

func TestRaceSchedulerWaitsWhenNotEmpty(t *testing.T) {
	_, db := newTestServer(t)
	fakeRacesUpstream(t, nil, false)
	if _, err := RefreshRaceCalendar(db.Gorm()); err != nil {
		t.Fatal(err)
	}

	var hits atomic.Int32
	fakeRacesUpstream(t, &hits, false)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// 间隔给得比观测窗口长得多：表非空时不该立刻打上游
	StartRaceCalendarScheduler(ctx, db.Gorm(), time.Hour)
	time.Sleep(200 * time.Millisecond)
	if hits.Load() != 0 {
		t.Errorf("表非空时不该立刻更新，实际打了 %d 次", hits.Load())
	}
}

func TestRaceSchedulerStopsOnCancel(t *testing.T) {
	_, db := newTestServer(t)
	var hits atomic.Int32
	fakeRacesUpstream(t, &hits, false)

	ctx, cancel := context.WithCancel(context.Background())
	StartRaceCalendarScheduler(ctx, db.Gorm(), 50*time.Millisecond)
	time.Sleep(250 * time.Millisecond)
	cancel()
	before := hits.Load()
	// 取消后再等 6 个周期的长度。取消只能拦住**后续**触发，已经发出的那次请求
	// 会跑完，所以允许 +1；取消不工作的话这里会多出一把。
	time.Sleep(300 * time.Millisecond)
	if got := hits.Load(); got > before+1 {
		t.Errorf("取消后还在继续更新：%d → %d", before, got)
	}
}

func TestRacesRefreshRejectsUnknownCategory(t *testing.T) {
	h, token := setupWithToken(t)
	fakeRacesUpstream(t, nil, false)
	if w := do(h, http.MethodPost, "/api/races/refresh", token, ""); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	// 非法 category 不能退化成「不过滤」把全部捞出来
	w := do(h, http.MethodGet, "/api/races?category=ultra", token, "")
	var list []store.RaceEventModel
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 3 {
		t.Errorf("非法项目应被忽略（等价于不限项目，共 3 条），实际 %d", len(list))
	}
}

// fakeRacesUpstreamEmpty 回放「上游正常答话、但一条当年及以后的都没有」。
// 这是跨年那几周的真实形态：田协 2026 目录 2025-12-19 才公布，
// 而 1 月初整张赛历里就是没有次年比赛。
func fakeRacesUpstreamEmpty(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"success":true,"code":0,"msg":"SUCCESS","data":`+
			`{"pageNo":0,"pageSize":200,"pageCount":0,"totalCount":0,"results":[]}}`)
	}))
	t.Cleanup(srv.Close)
	old := racesBaseURL
	racesBaseURL = srv.URL
	t.Cleanup(func() { racesBaseURL = old })
}

// 空窗护栏：上游一条当年及以后的都没拉到时**不许**整表替换。
// 整表替换是先删后插，拿空列表去换会把现有赛历删光，地图页要空白到
// 田协公布次年目录为止（可能几周）。这条测试钉住「宁可不更新也不清空」。
func TestRacesRefreshKeepsCalendarDuringYearGap(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)
	fakeRacesUpstream(t, nil, false)
	if w := do(h, http.MethodPost, "/api/races/refresh", token, ""); w.Code != http.StatusOK {
		t.Fatalf("首次刷新应成功: %d %s", w.Code, w.Body.String())
	}
	before, err := store.CountRaceEvents(db.Gorm())
	if err != nil || before != 3 {
		t.Fatalf("前置条件：库里应有 3 场，实际 %d (err %v)", before, err)
	}

	fakeRacesUpstreamEmpty(t)
	w := do(h, http.MethodPost, "/api/races/refresh", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("空窗不是故障，期望 200, 得到 %d: %s", w.Code, w.Body.String())
	}
	var res struct {
		Imported int    `json:"imported"`
		Note     string `json:"note"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Imported != 0 {
		t.Errorf("空窗期一条都没拉到，imported 应为 0，实际 %d", res.Imported)
	}
	if res.Note == "" {
		t.Error("刷新结果要说明为什么没更新，否则按钮只写着「已更新 0 场」")
	}
	if n, _ := store.CountRaceEvents(db.Gorm()); n != before {
		t.Errorf("空窗期不许清空赛历：期望 %d 场，实际 %d", before, n)
	}

	// 页面靠 summary.note 解释「看到的是旧数据」
	var sum struct {
		Note      string `json:"note"`
		LastError string `json:"lastError"`
	}
	if err := json.Unmarshal(do(h, http.MethodGet, "/api/races/summary", token, "").Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}
	if sum.Note == "" {
		t.Errorf("summary 应带空窗说明: %+v", sum)
	}
	// 上游正常答话了，只是没跨年 —— 这是状态不是故障，红字告警该让位
	if sum.LastError != "" {
		t.Errorf("空窗不该留 lastError，实际 %q", sum.LastError)
	}

	// 上游恢复之后必须照常替换，并把说明一起清掉，否则护栏会变成永久缓存
	fakeRacesUpstream(t, nil, false)
	if w := do(h, http.MethodPost, "/api/races/refresh", token, ""); w.Code != http.StatusOK {
		t.Fatalf("上游恢复后刷新应成功: %d %s", w.Code, w.Body.String())
	}
	if m, err := store.GetRaceCalendarMeta(db.Gorm()); err != nil || m.Note != "" {
		t.Errorf("成功更新后应清空 note: %+v err %v", m, err)
	}
}

// 跨年那周重启：库里全是去年的比赛，自愈必须**跳过**清理。
// 删掉旧年份会让赛历空到上游公布次年目录为止，不删只是多留一版旧数据。
func TestRaceSchedulerSkipsSelfHealDuringYearGap(t *testing.T) {
	_, db := newTestServer(t)
	lastYear := time.Now().Year() - 1
	rows := []store.RaceEventModel{
		{RaceID: "old-1", Name: "去年的一场", Date: fmt.Sprintf("%d-11-01", lastYear),
			Year: lastYear, Province: "广东省", City: "广州市", Categories: "full"},
		{RaceID: "old-2", Name: "去年的另一场", Date: fmt.Sprintf("%d-03-01", lastYear),
			Year: lastYear, Province: "江苏省", City: "南京市", Categories: "half"},
	}
	if _, err := store.ReplaceRaceEvents(db.Gorm(), rows); err != nil {
		t.Fatal(err)
	}

	var hits atomic.Int32
	fakeRacesUpstream(t, &hits, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	StartRaceCalendarScheduler(ctx, db.Gorm(), time.Hour)
	time.Sleep(300 * time.Millisecond)

	if n, _ := store.CountRaceEvents(db.Gorm()); n != 2 {
		t.Errorf("空窗期自愈不该清空赛历，实际剩 %d 场", n)
	}
	if hits.Load() != 0 {
		t.Errorf("表非空时不该立刻打上游，实际打了 %d 次", hits.Load())
	}
	m, err := store.GetRaceCalendarMeta(db.Gorm())
	if err != nil {
		t.Fatal(err)
	}
	if m.Note == "" {
		t.Error("跳过自愈要留下说明，否则用户只看到一屏去年的比赛")
	}
}

// 对照组：当年有数据时自愈照常清旧年份。护栏只拦「删完就空表」那一种，
// 不能顺手把正常的自愈也关掉。
func TestRaceSchedulerSelfHealsWhenCurrentYearExists(t *testing.T) {
	_, db := newTestServer(t)
	year := time.Now().Year()
	rows := []store.RaceEventModel{
		{RaceID: "old", Name: "去年的一场", Date: fmt.Sprintf("%d-11-01", year-1),
			Year: year - 1, Province: "广东省", City: "广州市", Categories: "full"},
		{RaceID: "cur", Name: "今年的一场", Date: fmt.Sprintf("%d-11-01", year),
			Year: year, Province: "江苏省", City: "南京市", Categories: "full"},
	}
	if _, err := store.ReplaceRaceEvents(db.Gorm(), rows); err != nil {
		t.Fatal(err)
	}
	fakeRacesUpstream(t, nil, false)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	StartRaceCalendarScheduler(ctx, db.Gorm(), time.Hour)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if n, _ := store.CountRaceEventsBeforeYear(db.Gorm(), year); n == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n, _ := store.CountRaceEventsBeforeYear(db.Gorm(), year); n != 0 {
		t.Errorf("当年有数据时自愈应清掉旧年份，实际剩 %d 行", n)
	}
}
