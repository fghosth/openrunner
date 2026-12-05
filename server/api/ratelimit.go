package api

// 认证端点速率限流（debt-sprint 票 06，Round 3 安全挂账收尾）。
//
// 内存令牌桶、无新依赖。局限（有意接受，单用户自托管场景）：
//   - 重启清零；多实例不共享计数。
//   - 键取 X-Forwarded-For 首项（Docker 部署常在反代后，否则全员共享一个桶），
//     没有 XFF 时用 RemoteAddr。直连暴露时攻击者可伪造 XFF 换桶——
//     防爆破成本门槛而已，不是边界防御；反代部署请自行剥掉外部 XFF。
//   - 只在登录「成功」时清零计数（见 resetOnSuccess 注释）：
//     爆破全是失败尝试，正常用户登录成功即回到满桶（见 rateLimitAuth）。

import (
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type tokenBucket struct {
	tokens float64
	last   time.Time
}

// rateLimiter 是按 key 分桶的令牌桶。now 可注入，测试免等窗口。
type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*tokenBucket
	rate    float64 // 每秒补充的令牌数
	burst   float64 // 桶容量
	now     func() time.Time
}

func newRateLimiter(perMinute, burst float64) *rateLimiter {
	return &rateLimiter{
		buckets: map[string]*tokenBucket{},
		rate:    perMinute / 60,
		burst:   burst,
		now:     time.Now,
	}
}

// allow 消耗一个令牌；被拒时返回建议的 Retry-After 秒数（向上取整）。
func (l *rateLimiter) allow(key string) (retryAfterSecs int, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweepLocked(now)
	b := l.buckets[key]
	if b == nil {
		b = &tokenBucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = math.Min(l.burst, b.tokens+secondsOr0(now.Sub(b.last))*l.rate)
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return 0, true
	}
	need := (1 - b.tokens) / l.rate
	return int(math.Ceil(need)), false
}

// bucketIdleTTL 是桶的闲置寿命：超过这么久没被碰过、而且已经回满的桶可以丢。
//
// 为什么要回收：键来自 X-Forwarded-For 首项，而文件头已经承认直连时攻击者
// 可以伪造 XFF 换桶 —— 不回收就是「伪造百万个 XFF → 百万个桶 → 无界内存」，
// 把「限制爆破」变成「可以打 OOM」。
const bucketIdleTTL = 10 * time.Minute

// sweepLocked 丢弃「闲置且已回满」的桶。调用方必须持锁。
//
// **只丢回满的**：还有欠账的桶必须留着，否则攻击者只要先把自己打到限流，
// 再等 TTL 过去换一个伪造的 XFF 就拿到新的满桶。回满的桶与不存在的桶
// 行为完全一致（首次访问本来就从满桶开始），所以丢它不改变任何判定。
func (l *rateLimiter) sweepLocked(now time.Time) {
	if len(l.buckets) < sweepThreshold {
		return // 小表不值得每请求扫一遍
	}
	for k, b := range l.buckets {
		full := b.tokens+secondsOr0(now.Sub(b.last))*l.rate >= l.burst
		if full && now.Sub(b.last) > bucketIdleTTL {
			delete(l.buckets, k)
		}
	}
}

// sweepThreshold 是触发清扫的桶数下限。正常只有个位数来源 IP，
// 超过这个数基本就意味着有人在换 XFF 刷桶。
const sweepThreshold = 1024

// reset 清空某 key 的欠账（登录成功后调用）。
func (l *rateLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, key)
}

// secondsOr0 防时钟回拨产生负间隔。
func secondsOr0(d time.Duration) float64 {
	if d < 0 {
		return 0
	}
	return d.Seconds()
}

// clientIP 取限流键用的来源地址（见文件头 XFF 权衡说明）。
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if first, _, _ := strings.Cut(xff, ","); first != "" {
			return strings.TrimSpace(first)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// statusProbe 只为了看响应码，不缓冲 body。
type statusProbe struct {
	http.ResponseWriter
	status int
}

func (s *statusProbe) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// rateLimitAuth 把限流挂在 auth 处理器上（不引中间件框架，mux 直接包）。
func rateLimitAuth(l *rateLimiter, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := clientIP(r)
		if retry, ok := l.allow(key); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(retry))
			writeError(w, http.StatusTooManyRequests, "尝试过于频繁，请稍后再试")
			return
		}
		probe := &statusProbe{ResponseWriter: w, status: http.StatusOK}
		next(probe, r)
		// 成功（2xx）说明是本人登录，清零失败计数；
		// 400（请求体本身非法：空字段、短密码、坏 JSON）没打到密码校验，
		// 一并清零——否则表单试错会被误伤成爆破限流（票 06 测试暴露）。
		// 401/409 保留欠账，继续累计到 429。
		if (probe.status >= 200 && probe.status < 300) || probe.status == http.StatusBadRequest {
			l.reset(key)
		}
	}
}
