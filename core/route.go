package core

import "math"

// 同路线匹配（票 05，Strava 意义上的 Matched Activities）。
//
// 判据刻意与轨迹墙的同路线聚类保持一致：**起终点都够近 + 总距离够像**。
// 不做完整轨迹相似度（Fréchet / Hausdorff）——那需要为每条轨迹存降采样指纹、
// 还要定绕行容差，而实际诉求就是「我门口这条环线今天比上次快了多少」，
// 起终点 + 距离已经能把绝大多数反复跑的路线分开，且不会把方向相反的
// 两条路错配到一起（终点差得远）。

const (
	// RouteEndpointRadiusM 是起（终）点算同一个点的半径。
	// 轨迹墙那边用的是 |Δlat|<0.005 && |Δlon|<0.005，约等于纬度 556 m、
	// 经度在中纬度 480 m 上下；这里统一用大圆距离 550 m，比墙略松一点点，
	// 差别只在贴边的那批，不会让同一批路线在两个页面给出矛盾的答案。
	RouteEndpointRadiusM = 550.0

	// RouteDistanceSlackM 是总距离的容差。2 km 与轨迹墙的 2 km 桶同量级：
	// 同一条环线少跑一圈或多绕一段，差不出这个数。
	RouteDistanceSlackM = 2000.0
)

// HaversineM 两点间大圆距离（米）。
func HaversineM(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371000.0
	p1 := lat1 * math.Pi / 180
	p2 := lat2 * math.Pi / 180
	dLat := p2 - p1
	dLon := (lon2 - lon1) * math.Pi / 180
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(p1)*math.Cos(p2)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

// RouteFingerprint 是一场活动的路线指纹：起终点坐标 + 总距离。
type RouteFingerprint struct {
	StartLat  float64 `json:"startLat"`
	StartLon  float64 `json:"startLon"`
	EndLat    float64 `json:"endLat"`
	EndLon    float64 `json:"endLon"`
	DistanceM float64 `json:"distanceM"`
}

// Valid 判断指纹是否可用。
//
// 坐标 0,0 是「没记录」而不是赤道上的本初子午线交点，必须当缺失处理。
func (r RouteFingerprint) Valid() bool {
	return r.DistanceM > 0 &&
		IsValidCoordinate(r.StartLat, r.StartLon) &&
		IsValidCoordinate(r.EndLat, r.EndLon)
}

// SameRoute 判断两条指纹是否同一条路线。
func SameRoute(a, b RouteFingerprint) bool {
	if !a.Valid() || !b.Valid() {
		return false
	}
	if math.Abs(a.DistanceM-b.DistanceM) > RouteDistanceSlackM {
		return false
	}
	return HaversineM(a.StartLat, a.StartLon, b.StartLat, b.StartLon) <= RouteEndpointRadiusM &&
		HaversineM(a.EndLat, a.EndLon, b.EndLat, b.EndLon) <= RouteEndpointRadiusM
}

// RouteEndpointsFromStream 从流的经纬度通道取起终点。
//
// 坐标缺测填 0，所以跳过 0 值找第一个/最后一个可用点，而不是死拿首尾；
// 全程没有可用坐标时返回全 0（Valid 会判成没数据）。
// RouteEndpointsFromStream 返回起点与终点（起点复用 RouteEndpoints，终点反向找）。
func RouteEndpointsFromStream(st Stream) (sLat, sLon, eLat, eLon float64) {
	n := len(st.Latitude)
	if len(st.Longitude) < n {
		n = len(st.Longitude)
	}
	for i := 0; i < n; i++ {
		if IsValidCoordinate(st.Latitude[i], st.Longitude[i]) {
			sLat, sLon = st.Latitude[i], st.Longitude[i]
			break
		}
	}
	for i := n - 1; i >= 0; i-- {
		if IsValidCoordinate(st.Latitude[i], st.Longitude[i]) {
			eLat, eLon = st.Latitude[i], st.Longitude[i]
			break
		}
	}
	return
}
