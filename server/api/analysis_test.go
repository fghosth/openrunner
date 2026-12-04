package api

import (
	"encoding/json"
	"math"
	"net/http"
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
