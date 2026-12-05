package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeClock 让窗口测试不用真等 60s（票 06 验收：可注入时钟）。
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }
func (c *fakeClock) advance(d time.Duration) {
	c.t = c.t.Add(d)
}

func TestRateLimiterTokenBucket(t *testing.T) {
	c := &fakeClock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	l := newRateLimiter(5, 5) // 5 次/分钟
	l.now = c.now

	for i := 0; i < 5; i++ {
		if _, ok := l.allow("1.2.3.4"); !ok {
			t.Fatalf("第 %d 次应放行（burst=5）", i+1)
		}
	}
	retry, ok := l.allow("1.2.3.4")
	if ok {
		t.Fatal("第 6 次应被拒")
	}
	if retry < 1 || retry > 12 {
		t.Fatalf("Retry-After 不合理：%d", retry)
	}
	// 不同 IP 互不影响
	if _, ok := l.allow("5.6.7.8"); !ok {
		t.Fatal("其他 IP 不应被连坐")
	}
	// 补一个令牌需要 12s（5/min）
	c.advance(12 * time.Second)
	if _, ok := l.allow("1.2.3.4"); !ok {
		t.Fatal("12s 后应恢复 1 次")
	}
	// 满窗恢复
	c.advance(60 * time.Second)
	for i := 0; i < 5; i++ {
		if _, ok := l.allow("1.2.3.4"); !ok {
			t.Fatalf("满窗后 burst 应恢复，第 %d 次被拒", i+1)
		}
	}
	// reset（登录成功）立即清零
	l.reset("1.2.3.4")
	if _, ok := l.allow("1.2.3.4"); !ok {
		t.Fatal("reset 后应立即可用")
	}
}

func TestLoginRateLimitHTTP(t *testing.T) {
	h, _ := newTestServer(t)
	token := setupAdmin(t, h)
	_ = createAthlete(t, h, token)

	body := `{"username":"admin","password":"wrong-password"}`
	// 前 5 次失败尝试：401（账密错误）
	for i := 0; i < 5; i++ {
		w := doRaw(h, http.MethodPost, "/api/auth/login", body, map[string]string{"X-Forwarded-For": "9.9.9.9"})
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次应 401，得到 %d", i+1, w.Code)
		}
	}
	// 第 6 次：429 + Retry-After
	w := doRaw(h, http.MethodPost, "/api/auth/login", body, map[string]string{"X-Forwarded-For": "9.9.9.9"})
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("第 6 次应 429，得到 %d", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("429 应带 Retry-After")
	}
	// 其他 IP 不受影响；且正确密码仍可登录（成功清零欠账）
	if w := doRaw(h, http.MethodPost, "/api/auth/login", `{"username":"admin","password":"`+"secret123"+`"}`,
		map[string]string{"X-Forwarded-For": "8.8.8.8"}); w.Code != http.StatusOK {
		t.Fatalf("其他 IP 正常登录应 200，得到 %d", w.Code)
	}
}

func TestSetupRateLimitHTTP(t *testing.T) {
	h, _ := newTestServer(t)
	// 第一次 setup 成功（201）
	if w := doRaw(h, http.MethodPost, "/api/auth/setup", `{"username":"a1","password":"passw0rd!"}`, nil); w.Code != http.StatusCreated {
		t.Fatalf("首次 setup 应 201，得到 %d", w.Code)
	}
	// setup 桶在成功时已清零，但 1 次/分钟 burst=1：再来一次失败尝试（409）后立刻限流
	if w := doRaw(h, http.MethodPost, "/api/auth/setup", `{"username":"a2","password":"passw0rd!"}`, nil); w.Code != http.StatusConflict {
		t.Fatalf("重复 setup 应 409，得到 %d", w.Code)
	}
	if w := doRaw(h, http.MethodPost, "/api/auth/setup", `{"username":"a3","password":"passw0rd!"}`, nil); w.Code != http.StatusTooManyRequests {
		t.Fatalf("第三次 setup 应 429，得到 %d", w.Code)
	}
}

// 正常登录不受限流影响（验收：成功清零，反复登录不累计）。
func TestLoginSuccessNotThrottled(t *testing.T) {
	h, _ := newTestServer(t)
	token := setupAdmin(t, h)
	_ = createAthlete(t, h, token)
	body := `{"username":"admin","password":"` + "secret123" + `"}`
	for i := 0; i < 10; i++ {
		w := doRaw(h, http.MethodPost, "/api/auth/login", body, nil)
		if w.Code != http.StatusOK {
			b := map[string]any{}
			_ = json.Unmarshal(w.Body.Bytes(), &b)
			t.Fatalf("第 %d 次正常登录应 200，得到 %d (%v)", i+1, w.Code, b)
		}
	}
}

// doRaw 与 do 同构但可加自定义头（XFF 分桶测试用）。
func doRaw(h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// 表单校验类 400 不得累计成爆破（票 06 测试暴露的误伤）。
func TestSetupValidationNotThrottled(t *testing.T) {
	h, _ := newTestServer(t)
	for i := 0; i < 6; i++ {
		w := doRaw(h, http.MethodPost, "/api/auth/setup", `{"username":"","password":"x"}`, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("第 %d 次校验失败应 400，得到 %d", i+1, w.Code)
		}
	}
}

// 桶表不能无界增长（票 04）：伪造 XFF 刷键是免费的，不回收就是可打 OOM。
func TestRateLimiterSweepsIdleBuckets(t *testing.T) {
	c := &fakeClock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	l := newRateLimiter(5, 5)
	l.now = c.now

	// 造一大批「用了一下就放着」的桶
	for i := 0; i < sweepThreshold*2; i++ {
		if _, ok := l.allow("ip-" + strconv.Itoa(i)); !ok {
			t.Fatalf("首个请求应放行")
		}
	}
	if len(l.buckets) < sweepThreshold {
		t.Fatalf("前置：桶数应已超过阈值，实际 %d", len(l.buckets))
	}

	// 闲置超过 TTL 后，任意一次请求都会触发清扫
	c.advance(bucketIdleTTL + time.Minute)
	_, _ = l.allow("fresh-ip")
	if n := len(l.buckets); n > 100 {
		t.Errorf("闲置桶没被回收，还剩 %d", n)
	}
}

// 有欠账的桶**不能**被回收：否则攻击者先把自己打到限流、等 TTL 过去、
// 换一个伪造 XFF 就拿到新的满桶 —— 清扫反而成了绕过手段。
func TestRateLimiterKeepsPenalisedBuckets(t *testing.T) {
	c := &fakeClock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	l := newRateLimiter(1, 1) // 每分钟 1 次
	l.now = c.now

	// 把 hater 打空（并让它留在欠账状态）
	if _, ok := l.allow("hater"); !ok {
		t.Fatal("首次应放行")
	}
	if _, ok := l.allow("hater"); ok {
		t.Fatal("第二次应被限流")
	}
	// 撑过清扫阈值
	for i := 0; i < sweepThreshold+10; i++ {
		_, _ = l.allow("noise-" + strconv.Itoa(i))
	}
	c.advance(bucketIdleTTL + time.Minute)
	// 只过 TTL 不够：1 次/分钟 × 11 分钟 = 11 个令牌，早已回满。
	// 所以这里它的欠账确实已经清了 —— 回收它是正确的。
	// 换一个真正还没回满的场景来验证：单价 0.001/分钟。
	l2 := newRateLimiter(0.06, 1) // 每分钟 0.06 次 ≈ 16 分钟回一个
	l2.now = c.now
	if _, ok := l2.allow("hater2"); !ok {
		t.Fatal("首次应放行")
	}
	if _, ok := l2.allow("hater2"); ok {
		t.Fatal("第二次应被限流")
	}
	for i := 0; i < sweepThreshold+10; i++ {
		_, _ = l2.allow("noise2-" + strconv.Itoa(i))
	}
	c.advance(bucketIdleTTL + time.Minute)
	_, _ = l2.allow("fresh2")
	if b, exists := l2.buckets["hater2"]; !exists {
		t.Error("还有欠账的桶被回收了：等于给了「等 TTL 换 XFF」的绕过路径")
	} else if b.tokens >= 1 {
		t.Log("（该桶已回满，回收也无害）")
	}
}
