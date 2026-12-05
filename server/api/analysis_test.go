package api

import (
	"encoding/json"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fghosth/openrunner/core"
	"github.com/fghosth/openrunner/server/store"
)

// hillyStream 造一条「前 2km 上坡 8%、后 2km 下坡」的对称跑步流：
// GAP 必须比实际配速快（上坡占的便宜比下坡还的少），且平路对照能验证没被改动。
func hillyStream() (core.Stream, core.Activity) {
	st := core.Stream{RecIntervalSecs: 1}
	act := core.Activity{
		Sport:     core.SportRun,
		StartTime: time.Date(2026, 3, 1, 8, 0, 0, 0, time.Local),
		Duration:  1200 * time.Second,
		TimerSecs: 1200,
	}
	const kph = 12.0
	metersPerSec := kph / 3.6
	for i := 0; i < 1200; i++ {
		d := float64(i) * metersPerSec
		alt := 20.0
		if d < 2000 {
			alt = 20 + d*0.08
		} else {
			alt = 20 + 2000*0.08 - (d-2000)*0.08
		}
		st.SpeedKph = append(st.SpeedKph, kph)
		st.DistanceM = append(st.DistanceM, d)
		st.AltitudeM = append(st.AltitudeM, alt)
		st.HeartRate = append(st.HeartRate, 150)
	}
	act.Distance = st.DistanceM[len(st.DistanceM)-1]
	return st, act
}

func TestAnalysisEndpoints(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)
	createAthlete(t, h, token)
	stream, act := hillyStream()
	id, err := store.CreateActivityWithStream(db.Gorm(), 1, act, stream, "manual", "")
	if err != nil {
		t.Fatal(err)
	}

	// --- GAP ---
	w := do(h, http.MethodGet, "/api/athletes/1/activities/1/gap", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("gap %d %s", w.Code, w.Body.String())
	}
	var gap struct {
		GapSecsPerKm    float64 `json:"gapSecsPerKm"`
		ActualSecsPerKm float64 `json:"actualSecsPerKm"`
		AdjustedM       float64 `json:"adjustedDistanceM"`
		ActualM         float64 `json:"actualDistanceM"`
		Flat            bool    `json:"flat"`
		Model           string  `json:"model"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &gap); err != nil {
		t.Fatal(err)
	}
	if gap.Flat {
		t.Error("有海拔数据不该判成 flat")
	}
	if gap.Model != "minetti-2002" {
		t.Errorf("要如实报模型出处，实际 %q", gap.Model)
	}
	if !(gap.GapSecsPerKm < gap.ActualSecsPerKm) {
		t.Errorf("上坡为主的路线 GAP 应快于实际配速：gap=%.1f actual=%.1f", gap.GapSecsPerKm, gap.ActualSecsPerKm)
	}
	if !(gap.AdjustedM > gap.ActualM) {
		t.Errorf("有坡时修正距离应大于实际距离：%v vs %v", gap.AdjustedM, gap.ActualM)
	}

	// --- 最好成绩 + 时长曲线 ---
	w = do(h, http.MethodGet, "/api/athletes/1/activities/1/efforts", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("efforts %d", w.Code)
	}
	var eff struct {
		Efforts []struct {
			Kind  string  `json:"kind"`
			Label string  `json:"label"`
			Secs  float64 `json:"secs"`
		} `json:"efforts"`
		Speed []struct {
			Secs  float64 `json:"secs"`
			Value float64 `json:"value"`
		} `json:"speed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &eff); err != nil {
		t.Fatal(err)
	}
	// 2km 的活动：1K 该有，5K 不该有
	var has1k, has5k bool
	for _, e := range eff.Efforts {
		switch e.Label {
		case "1K":
			has1k = true
		case "5K":
			has5k = true
		}
	}
	if !has1k || has5k {
		t.Errorf("1K=%v 5K=%v，2km 活动应只有 1K", has1k, has5k)
	}
	if len(eff.Speed) == 0 {
		t.Error("有速度流就该给出时长曲线")
	}

	// --- 分段 ---
	w = do(h, http.MethodGet, "/api/athletes/1/activities/1/splits", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("splits %d", w.Code)
	}
	var sp struct {
		Splits []struct {
			Index int     `json:"index"`
			Secs  float64 `json:"secs"`
		} `json:"splits"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &sp); err != nil {
		t.Fatal(err)
	}
	if sp.Source != "auto-km" {
		t.Errorf("设备分段尚未落库，必须如实标 auto-km，实际 %q", sp.Source)
	}
	if len(sp.Splits) < 2 {
		t.Fatalf("2km 应至少两段，实际 %d", len(sp.Splits))
	}
	for _, s := range sp.Splits {
		if math.Abs(s.Secs-300) > 5 {
			t.Errorf("12 kph 每公里应约 300s，实际 %v", s.Secs)
		}
	}

	// --- 个人最佳页 ---
	w = do(h, http.MethodGet, "/api/athletes/1/best-efforts", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("best-efforts %d", w.Code)
	}
	var pb struct {
		Records []struct {
			Kind       string  `json:"kind"`
			Label      string  `json:"label"`
			Seconds    float64 `json:"seconds"`
			DistanceM  float64 `json:"distanceM"`
			ActivityID uint    `json:"activityId"`
			Date       string  `json:"date"`
		} `json:"records"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &pb); err != nil {
		t.Fatal(err)
	}
	if len(pb.Records) == 0 {
		t.Fatal("PB 表为空")
	}
	kinds := map[string]int{}
	for _, r := range pb.Records {
		if r.ActivityID != id {
			t.Errorf("PB 指向了不存在的活动 %d", r.ActivityID)
		}
		if r.Date == "" {
			t.Error("PB 必须带日期")
		}
		kinds[r.Kind]++
	}
	if kinds["distance"] == 0 || kinds["duration"] == 0 {
		t.Errorf("PB 表应同时含距离类与时长类，实际 %v", kinds)
	}
}

// 设备分段优先于自动每公里分段（票 04）。
//
// 两者的边界能差几百米，把自动分段冒充设备分段是最糟糕的错法：
// 用户会拿它去核对训练课里的「第 3 圈 400m」。
func TestSplitsPrefersDeviceLaps(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)
	createAthlete(t, h, token)
	stream, act := hillyStream()
	act.Laps = core.CleanLaps([]core.Lap{
		{DistanceM: 1500, Secs: 400, AvgHr: 148},
		{DistanceM: 2500, Secs: 600, AvgHr: 155},
	})
	if _, err := store.CreateActivityWithStream(db.Gorm(), 1, act, stream, "manual", ""); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/athletes/1/activities/1/splits", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("splits %d", w.Code)
	}
	var sp struct {
		Splits []struct {
			Index int     `json:"index"`
			ToM   float64 `json:"toM"`
			Secs  float64 `json:"secs"`
			AvgHr float64 `json:"avgHr"`
		} `json:"splits"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &sp); err != nil {
		t.Fatal(err)
	}
	if sp.Source != "device" {
		t.Fatalf("有设备分段必须标 device，实际 %q", sp.Source)
	}
	if len(sp.Splits) != 2 {
		t.Fatalf("应给出设备的 2 段，实际 %d", len(sp.Splits))
	}
	if sp.Splits[0].ToM != 1500 || sp.Splits[1].ToM != 4000 {
		t.Errorf("累计距离应按设备段：%+v", sp.Splits)
	}
	if sp.Splits[0].AvgHr != 148 {
		t.Errorf("设备段的平均心率丢了：%+v", sp.Splits[0])
	}
	// 配速按该段自己的距离：1500m/400s = 266.67 s/km
	if math.Abs(sp.Splits[0].Secs/sp.Splits[0].ToM*1000-266.6667) > 0.01 {
		t.Errorf("第一段配速不对：%+v", sp.Splits[0])
	}
}

// gpsRun 造一条有 GPS 的跑步：起点 (lat0,lon0)，终点向纬度方向偏移 endDeg。
func gpsRun(lat0, lon0, endDeg, kph float64, secs int, start time.Time) (core.Stream, core.Activity) {
	st := core.Stream{RecIntervalSecs: 1}
	act := core.Activity{
		Sport: core.SportRun, StartTime: start,
		Duration: time.Duration(secs) * time.Second, TimerSecs: secs,
	}
	metersPerSec := kph / 3.6
	n := secs
	for i := 0; i < n; i++ {
		f := float64(i) / float64(max(n-1, 1))
		st.Latitude = append(st.Latitude, lat0+endDeg*f)
		st.Longitude = append(st.Longitude, lon0)
		st.SpeedKph = append(st.SpeedKph, kph)
		st.DistanceM = append(st.DistanceM, float64(i)*metersPerSec)
	}
	act.Distance = st.DistanceM[len(st.DistanceM)-1]
	return st, act
}

// 同路线历史对比（票 05）：场数、名次、最快、与最快的差值。
func TestActivityMatches(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)
	createAthlete(t, h, token)
	base := time.Date(2026, 3, 1, 8, 0, 0, 0, time.Local)
	const day = 24 * time.Hour

	mk := func(lat0, kph float64, secs int, when time.Time) uint {
		st, act := gpsRun(lat0, 121.5, 0.01, kph, secs, when)
		id, err := store.CreateActivityWithStream(db.Gorm(), 1, act, st, "manual", "")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	// 名次与差值都按**配速**，所以"最快"那场要真的配速更快才行；
	// 三场都用同一配速、只改时长的老写法在新口径下没有区分度。
	idA := mk(31.2, 12, 1000, base)     // 本场：约 300 s/km
	mk(31.2005, 13, 900, base.Add(day)) // 同路线，约 277 s/km，最快
	mk(31.25, 12, 800, base.Add(2*day)) // 另一条路线（起点差约 5km）

	var got struct {
		Matched bool `json:"matched"`
		Count   int  `json:"count"`
		Rank    int  `json:"rank"`
		Best    struct {
			ActivityID uint    `json:"activityId"`
			Secs       float64 `json:"secs"`
			PaceSecs   float64 `json:"paceSecsPerKm"`
		} `json:"best"`
		Matches []struct {
			ActivityID  uint    `json:"activityId"`
			DeltaVsBest float64 `json:"deltaVsBestPaceSecs"`
			IsThisOne   bool    `json:"isThisOne"`
		} `json:"matches"`
	}
	w := do(h, http.MethodGet, "/api/athletes/1/activities/"+strconv.Itoa(int(idA))+"/matches", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("matches %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Matched || got.Count != 2 {
		t.Fatalf("同路线应有 2 场，实际 matched=%v count=%d", got.Matched, got.Count)
	}
	if got.Rank != 2 {
		t.Errorf("本场应排第 2，实际 %d", got.Rank)
	}
	if got.Best.Secs != 900 {
		t.Errorf("最快应为 900s，实际 %v", got.Best.Secs)
	}
	// 差值口径是**配速**（秒/公里）：本场 300 s/km、最快 277 s/km，差约 23s/km。
	// 旧断言写的是 100（总用时差），那个口径会让名次与配速列打架，
	// 见 TestActivityMatchesRanksByPaceNotTime。
	d := got.Matches[1].DeltaVsBest
	if d < 20 || d > 26 {
		t.Errorf("本场应比最快慢约 23 s/km，实际 %v", d)
	}
	if !got.Matches[1].IsThisOne {
		t.Error("本场没被标出来")
	}

	// 没匹配上的路线：如实给 matched=false，不给空表假装「跑过 0 次」
	w = do(h, http.MethodGet, "/api/athletes/1/activities/3/matches", token, "")
	var none struct {
		Matched bool   `json:"matched"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &none); err != nil {
		t.Fatal(err)
	}
	if none.Matched || none.Reason != "no-match" {
		t.Errorf("孤立路线应报 no-match，实际 %+v", none)
	}
}

// 计划课不当对比基准：它不是真实跑过的路线。曾经的 bug 是拿它自己按
// is_planned=false 过滤后缺席，名次算成 0，UI 显示「本场第 0 名」。
func TestMatchesRejectsPlannedTarget(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)
	createAthlete(t, h, token)
	base := time.Date(2026, 3, 1, 8, 0, 0, 0, time.Local)
	mk := func(planned bool) uint {
		act := core.Activity{Sport: core.SportRun, StartTime: base, Duration: 1000 * time.Second,
			TimerSecs: 1000, Distance: 3000, IsPlanned: planned}
		st := core.Stream{RecIntervalSecs: 1}
		for i := 0; i < 300; i++ {
			st.Latitude = append(st.Latitude, 31.2+float64(i)*1e-5)
			st.Longitude = append(st.Longitude, 121.5)
			st.DistanceM = append(st.DistanceM, float64(i)*10)
		}
		id, err := store.CreateActivityWithStream(db.Gorm(), 1, act, st, "manual", "")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	mk(false)
	mk(false)
	planned := mk(true)

	w := do(h, http.MethodGet, "/api/athletes/1/activities/"+strconv.Itoa(int(planned))+"/matches", token, "")
	var out struct {
		Matched bool   `json:"matched"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Matched || out.Reason != "planned" {
		t.Errorf("计划课应返回 matched=false/planned，实际 %+v", out)
	}
}

// 备份/恢复必须带上设备分段（v3）：少了它，一次「备份→恢复」就把分段全丢了，
// 而用户看不出任何异常。v2 老文件仍然可导入（laps 缺失按没有分段处理）。
func TestExportImportRoundTripKeepsLaps(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)
	createAthlete(t, h, token)
	stream, act := hillyStream()
	act.Laps = core.CleanLaps([]core.Lap{
		{DistanceM: 1500, Secs: 400, AvgHr: 148, ElevationM: 3},
		{DistanceM: 2500, Secs: 600, AvgHr: 155, ElevationM: 5},
	})
	if _, err := store.CreateActivityWithStream(db.Gorm(), 1, act, stream, "manual", ""); err != nil {
		t.Fatal(err)
	}

	w := do(h, http.MethodGet, "/api/athletes/1/export", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("export %d", w.Code)
	}
	body := w.Body.String()
	var dump struct {
		SchemaVersion int `json:"schemaVersion"`
		Activities    []struct {
			Laps []core.Lap `json:"laps"`
		} `json:"activities"`
	}
	if err := json.Unmarshal([]byte(body), &dump); err != nil {
		t.Fatal(err)
	}
	if dump.SchemaVersion < 3 {
		t.Errorf("带分段的导出应至少是 v3，实际 %d", dump.SchemaVersion)
	}
	if len(dump.Activities) != 1 || len(dump.Activities[0].Laps) != 2 {
		t.Fatalf("导出没带出分段：%+v", dump.Activities)
	}

	// 导入到另一个档案 → 分段必须原样回来（/splits 报 source=device）
	if w := do(h, http.MethodPost, "/api/athletes", token, `{"name":"恢复目标"}`); w.Code != http.StatusCreated {
		t.Fatalf("建档案 %d %s", w.Code, w.Body.String())
	}
	w = do(h, http.MethodPost, "/api/athletes/2/import", token, body)
	if w.Code != http.StatusOK {
		t.Fatalf("import %d %s", w.Code, w.Body.String())
	}
	var list []struct {
		ID uint `json:"id"`
	}
	lw := do(h, http.MethodGet, "/api/athletes/2/activities", token, "")
	if err := json.Unmarshal(lw.Body.Bytes(), &list); err != nil || len(list) == 0 {
		t.Fatalf("恢复后没有活动：%v %s", err, lw.Body.String())
	}
	sw := do(h, http.MethodGet, "/api/athletes/2/activities/"+strconv.Itoa(int(list[0].ID))+"/splits", token, "")
	var sp struct {
		Splits []struct {
			ToM float64 `json:"toM"`
		} `json:"splits"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal(sw.Body.Bytes(), &sp); err != nil {
		t.Fatal(err)
	}
	if sp.Source != "device" || len(sp.Splits) != 2 || sp.Splits[1].ToM != 4000 {
		t.Errorf("恢复后分段丢了：source=%q splits=%+v", sp.Source, sp.Splits)
	}
}

// 跨度异常的文件必须被导入端点拒绝（票 01）：一个 1KB 的 TCX 只要两个
// Trackpoint 相差几十年，旧实现会展开 23 亿步 × 8 通道 ≈ 149GB。
func TestImportRejectsAbsurdTimeSpan(t *testing.T) {
	h, _ := newTestServer(t)
	token := setupAdmin(t, h)
	createAthlete(t, h, token)
	tcx := `<?xml version="1.0"?><TrainingCenterDatabase><Activities><Activity Sport="Running">` +
		`<Id>2026-01-01T00:00:00Z</Id><Lap><TotalTimeSeconds>3600</TotalTimeSeconds><DistanceMeters>1000</DistanceMeters><Track>` +
		`<Trackpoint><Time>1900-01-01T00:00:00Z</Time><DistanceMeters>0</DistanceMeters></Trackpoint>` +
		`<Trackpoint><Time>2026-01-01T00:00:00Z</Time><DistanceMeters>1000</DistanceMeters></Trackpoint>` +
		`</Track></Lap></Activity></Activities></TrainingCenterDatabase>`
	w := uploadBytes(t, h, token, "1", "boom.tcx", []byte(tcx))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("126 年跨度的文件应 400，实际 %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "跨度") && !strings.Contains(w.Body.String(), "时间戳") {
		t.Errorf("错误信息没说清原因：%s", w.Body.String())
	}
}

// uploadBytes 用 multipart 上传一段内存内容（uploadFIT 只收文件路径）。
func uploadBytes(t *testing.T, h http.Handler, token, athleteID, name string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		defer pw.Close()
		fw, err := mw.CreateFormFile("file", name)
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if _, err := fw.Write(content); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = mw.Close()
	}()
	r, err := http.NewRequest(http.MethodPost, "/api/athletes/"+athleteID+"/activities/import", pr)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// 手工活动新建时就该有 timerSecs，不能等编辑一次才补上（票 07）。
func TestManualActivityHasTimerSecs(t *testing.T) {
	h, _ := newTestServer(t)
	token := setupAdmin(t, h)
	createAthlete(t, h, token)
	w := do(h, http.MethodPost, "/api/athletes/1/activities", token,
		`{"date":"2026-03-01","sport":"run","durationSecs":1800,"distanceM":5000}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("建活动 %d %s", w.Code, w.Body.String())
	}
	var act struct {
		DurationSecs int `json:"durationSecs"`
		TimerSecs    int `json:"timerSecs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &act); err != nil {
		t.Fatal(err)
	}
	if act.TimerSecs != act.DurationSecs || act.TimerSecs != 1800 {
		t.Errorf("手工活动 timerSecs 应等于 durationSecs：%+v", act)
	}
}

// 编码失败的响应必须是 5xx，不能是「200 + 半截 JSON」（票 06）。
func TestWriteJSONFailsLoudOnUnencodableBody(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, map[string]float64{"bad": math.Inf(1)})
	if rec.Code == http.StatusOK {
		t.Fatalf("不可序列化的响应不该返回 200：%s", rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("错误响应该仍是合法 JSON：%v / %s", err, rec.Body.String())
	}
	if body["error"] == "" {
		t.Error("错误响应缺 message")
	}
}

// 「已扫描最近 N 场跑步」的 N 必须是**真的扫了多少场**，不是最好成绩的条数。
// 之前这里填 len(records)，页面在 200+ 场数据上写着「已扫描最近 10 场跑步」。
func TestBestEffortsScannedCountsActivities(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)
	createAthlete(t, h, token)
	base := time.Date(2026, 3, 1, 8, 0, 0, 0, time.Local)
	// 5 场带流的跑步（各 1 小时，产出 10 条最好成绩）+ 1 场计划课（不参与）
	// + 1 场无流的跑步（不参与）。场次与记录条数**故意不相等**：
	// 两者相等时这个测试抓不出「把条数当场次」那个 bug。
	for i := 0; i < 5; i++ {
		st, act := gpsRun(31.2, 121.5, 0.01, 12, 3600+i*60, base.Add(time.Duration(i)*24*time.Hour))
		if _, err := store.CreateActivityWithStream(db.Gorm(), 1, act, st, "manual", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.CreateActivityWithStream(db.Gorm(), 1, core.Activity{
		Sport: core.SportRun, StartTime: base, Duration: time.Hour, TimerSecs: 3600,
		Distance: 10000, IsPlanned: true,
	}, core.Stream{RecIntervalSecs: 1, DistanceM: []float64{0, 100}}, "manual", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateActivityWithStream(db.Gorm(), 1, core.Activity{
		Sport: core.SportRun, StartTime: base, Duration: time.Hour, TimerSecs: 3600, Distance: 10000,
	}, core.Stream{}, "manual", ""); err != nil {
		t.Fatal(err)
	}

	w := do(h, http.MethodGet, "/api/athletes/1/best-efforts", token, "")
	var out struct {
		Records []map[string]any `json:"records"`
		Scanned int              `json:"scanned"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Scanned != 5 {
		t.Errorf("scanned 应为参与扫描的 5 场（计划课与无流的不算），实际 %d", out.Scanned)
	}
	if len(out.Records) == 0 {
		t.Fatal("没有最好成绩")
	}
	if out.Scanned == len(out.Records) {
		t.Errorf("scanned(%d) 不该等于记录条数(%d)：等于就说明又把条数当场次报了", out.Scanned, len(out.Records))
	}
}

// 同路线但**总距离不同**时，名次必须按配速排，不能按总用时。
//
// 同路线判定允许总距离差 2km（见 core.SameRoute），所以"用时短"可能只是
// 跑得短。旧实现按总用时排名，界面上就会出现「第 2 名配速更快却排在后面」，
// 而配速列和名次直接打架 —— 用户第一反应是数据错了。
func TestActivityMatchesRanksByPaceNotTime(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)
	createAthlete(t, h, token)
	base := time.Date(2026, 4, 1, 8, 0, 0, 0, time.Local)

	// 同一条路线（起终点相同），距离差 1.5km < 2km 容忍度：
	//   A：12 km/h × 3300s = 11.0 km，配速 300 s/km，用时 3300s
	//   B：11 km/h × 3100s =  9.5 km，配速 327 s/km，用时 3100s
	// B 用时更短但配速更慢 —— 按用时会把 B 排第一，按配速才是 A 第一。
	stA, actA := gpsRun(31.2, 121.5, 0.01, 12, 3300, base)
	idA, err := store.CreateActivityWithStream(db.Gorm(), 1, actA, stA, "manual", "")
	if err != nil {
		t.Fatal(err)
	}
	stB, actB := gpsRun(31.2, 121.5, 0.01, 11, 3100, base.Add(24*time.Hour))
	if _, err := store.CreateActivityWithStream(db.Gorm(), 1, actB, stB, "manual", ""); err != nil {
		t.Fatal(err)
	}

	var got struct {
		Matched bool `json:"matched"`
		Count   int  `json:"count"`
		Rank    int  `json:"rank"`
		Best    struct {
			ActivityID uint    `json:"activityId"`
			Secs       float64 `json:"secs"`
			PaceSecs   float64 `json:"paceSecsPerKm"`
		} `json:"best"`
		Matches []struct {
			ActivityID uint    `json:"activityId"`
			DistanceM  float64 `json:"distanceM"`
			Delta      float64 `json:"deltaVsBestPaceSecs"`
		} `json:"matches"`
	}
	w := do(h, http.MethodGet,
		"/api/athletes/1/activities/"+strconv.Itoa(int(idA))+"/matches", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("matches %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Matched || got.Count != 2 {
		t.Fatalf("同路线应有 2 场，实际 matched=%v count=%d", got.Matched, got.Count)
	}
	if got.Rank != 1 {
		t.Errorf("配速更快的一场应排第 1（按总用时会排第 2，那是旧 bug），实际 %d", got.Rank)
	}
	if got.Best.ActivityID != idA {
		t.Errorf("最快应为配速更快的那场")
	}
	// 名次必须与配速列单调一致：第 i 名的配速不得慢于第 i+1 名
	prev := -1.0
	for i, m := range got.Matches {
		if prev > 0 && m.Delta < prev-1e-9 {
			t.Errorf("第 %d 名的配速差(%v)比上一名还小，名次与配速列打架", i+1, m.Delta)
		}
		prev = m.Delta
	}
	if len(got.Matches) > 1 && got.Matches[1].DistanceM == 0 {
		t.Error("matches 应带 distanceM：不显示距离，不同长度的名次看起来像算错")
	}
}
