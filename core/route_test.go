package core

import (
	"math"
	"testing"
)

func TestHaversineKnownValues(t *testing.T) {
	// 1° 纬度 = R·π/180 = 6371000 × 0.0174533 ≈ 111194.9 m
	if d := HaversineM(0, 0, 1, 0); math.Abs(d-111194.9) > 1 {
		t.Errorf("1° 纬度应约 111195m，实际 %v", d)
	}
	if d := HaversineM(31.2, 121.5, 31.2, 121.5); d != 0 {
		t.Errorf("同点距离必须为 0，实际 %v", d)
	}
	// 对称性
	a := HaversineM(31.2, 121.5, 31.3, 121.6)
	b := HaversineM(31.3, 121.6, 31.2, 121.5)
	if math.Abs(a-b) > 1e-6 {
		t.Errorf("距离必须对称：%v vs %v", a, b)
	}
	// 0.005° 纬度 ≈ 556 m，用来对齐轨迹墙那套近似阈值
	if d := HaversineM(31.2, 121.5, 31.205, 121.5); d < 550 || d > 560 {
		t.Errorf("0.005° 纬度应在 550~560m，实际 %v", d)
	}
}

func fp(lat, lon, dist float64) RouteFingerprint {
	return RouteFingerprint{StartLat: lat, StartLon: lon, EndLat: lat, EndLon: lon, DistanceM: dist}
}

func TestSameRouteBasics(t *testing.T) {
	a := fp(31.2, 121.5, 10000)
	if !SameRoute(a, fp(31.2001, 121.5001, 10500)) {
		t.Error("起终点都够近、距离差 500m，应判同一条路线")
	}
	// 起点差约 1.1km（0.01° 纬度）→ 不同路线
	if SameRoute(a, fp(31.21, 121.5, 10000)) {
		t.Error("起点差 1km 以上不该算同一条路线")
	}
	// 距离差超过容差
	if SameRoute(a, fp(31.2, 121.5, 12500)) {
		t.Errorf("距离差超过 %vm 不该算同一条路线", int(RouteDistanceSlackM))
	}
	// 终点差得远：环线 vs 折返，不能错配
	out := RouteFingerprint{StartLat: 31.2, StartLon: 121.5, EndLat: 31.25, EndLon: 121.5, DistanceM: 10000}
	if SameRoute(a, out) {
		t.Error("起点相同但终点差 5km，不是同一条路线")
	}
}

func TestSameRouteRejectsMissingData(t *testing.T) {
	// 坐标 0,0 是「没记录」，不能当成赤道与本初子午线交点上的路线
	if SameRoute(RouteFingerprint{DistanceM: 5000}, RouteFingerprint{DistanceM: 5000}) {
		t.Error("没有坐标不该互相匹配")
	}
	if SameRoute(fp(31.2, 121.5, 0), fp(31.2, 121.5, 0)) {
		t.Error("没有距离不该匹配")
	}
}

func TestRouteEndpointsFromStreamSkipsGaps(t *testing.T) {
	st := Stream{
		Latitude:  []float64{0, 0, 31.2, 31.3, 0},
		Longitude: []float64{0, 0, 121.5, 121.6, 0},
	}
	sLat, sLon, eLat, eLon := RouteEndpointsFromStream(st)
	if sLat != 31.2 || sLon != 121.5 || eLat != 31.3 || eLon != 121.6 {
		t.Errorf("应跳过缺测的 0 坐标取首尾可用点，实际 %v,%v → %v,%v", sLat, sLon, eLat, eLon)
	}
	// 全程无坐标
	none := Stream{Latitude: []float64{0, 0}, Longitude: []float64{0, 0}}
	if a, b, c, d := RouteEndpointsFromStream(none); a != 0 || b != 0 || c != 0 || d != 0 {
		t.Error("无坐标应返回全 0")
	}
}
