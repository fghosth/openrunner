package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fghosth/openrunner/server/store"
	"golang.org/x/crypto/bcrypt"
)

// newTestServer 组装一个临时库 + 完整路由的测试服务，返回处理器与底层 DB（供构造过期 token 等用例）。
func newTestServer(t *testing.T) (http.Handler, *store.DB) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Logf("关闭测试库失败: %v", err)
		}
	})
	return NewMux(db.Gorm(), "test", nil), db
}

func do(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func setupAdmin(t *testing.T, h http.Handler) string {
	t.Helper()
	w := do(h, http.MethodPost, "/api/auth/setup", "", `{"username":"admin","password":"secret123"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("setup 失败: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return body.Token
}

func TestFirstRunSetup(t *testing.T) {
	h, _ := newTestServer(t)

	t.Run("未设账密时 status 报告需要设置", func(t *testing.T) {
		w := do(h, http.MethodGet, "/api/auth/status", "", "")
		if w.Code != http.StatusOK {
			t.Fatalf("期望 200, 得到 %d", w.Code)
		}
		var body struct {
			NeedsSetup bool `json:"needsSetup"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if !body.NeedsSetup {
			t.Fatal("期望 needsSetup=true")
		}
	})

	t.Run("setup 创建管理员并签发 token", func(t *testing.T) {
		w := do(h, http.MethodPost, "/api/auth/setup", "", `{"username":"admin","password":"secret123"}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("期望 201, 得到 %d: %s", w.Code, w.Body.String())
		}
		var body struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if body.Token == "" {
			t.Fatal("期望返回 token")
		}
	})

	t.Run("已设账密后 setup 被 409 拒绝", func(t *testing.T) {
		w := do(h, http.MethodPost, "/api/auth/setup", "", `{"username":"evil","password":"x123456"}`)
		if w.Code != http.StatusConflict {
			t.Fatalf("期望 409, 得到 %d", w.Code)
		}
	})

	t.Run("设置后 status 报告无需设置", func(t *testing.T) {
		w := do(h, http.MethodGet, "/api/auth/status", "", "")
		var body struct {
			NeedsSetup bool `json:"needsSetup"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if body.NeedsSetup {
			t.Fatal("期望 needsSetup=false")
		}
	})
}

func TestLogin(t *testing.T) {
	h, db := newTestServer(t)
	setupAdmin(t, h)

	t.Run("正确账密返回 token", func(t *testing.T) {
		w := do(h, http.MethodPost, "/api/auth/login", "", `{"username":"admin","password":"secret123"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("期望 200, 得到 %d", w.Code)
		}
		var body struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if body.Token == "" {
			t.Fatal("期望 token")
		}
	})

	t.Run("错误密码被 401 拒绝", func(t *testing.T) {
		w := do(h, http.MethodPost, "/api/auth/login", "", `{"username":"admin","password":"wrong"}`)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("期望 401, 得到 %d", w.Code)
		}
	})

	t.Run("未知用户被 401 拒绝", func(t *testing.T) {
		w := do(h, http.MethodPost, "/api/auth/login", "", `{"username":"nobody","password":"x12345"}`)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("期望 401, 得到 %d", w.Code)
		}
	})

	t.Run("过期的 token 被 401 拒绝", func(t *testing.T) {
		expired, err := store.SignExpiredTokenForTest(db, time.Now().Add(-time.Hour))
		if err != nil {
			t.Fatalf("构造过期 token 失败: %v", err)
		}
		w := do(h, http.MethodGet, "/api/athletes", expired, "")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("期望 401, 得到 %d", w.Code)
		}
	})
}

func TestAuthRequired(t *testing.T) {
	h, _ := newTestServer(t)

	t.Run("无 token 访问受保护 API 被拒", func(t *testing.T) {
		w := do(h, http.MethodGet, "/api/athletes", "", "")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("期望 401, 得到 %d", w.Code)
		}
	})

	t.Run("伪造 token 被拒", func(t *testing.T) {
		w := do(h, http.MethodGet, "/api/athletes", "fake.token.here", "")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("期望 401, 得到 %d", w.Code)
		}
	})
}

func TestSetupValidation(t *testing.T) {
	h, _ := newTestServer(t)

	cases := []struct {
		name, body string
		want       int
	}{
		{"缺少用户名", `{"password":"x123456"}`, http.StatusBadRequest},
		{"密码过短", `{"username":"a","password":"12345"}`, http.StatusBadRequest},
		{"非法 JSON", `{`, http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := do(h, http.MethodPost, "/api/auth/setup", "", c.body)
			if w.Code != c.want {
				t.Fatalf("期望 %d, 得到 %d (%s)", c.want, w.Code, w.Body.String())
			}
		})
	}
}

// TestChangePassword 覆盖票 23：修改密码端点，以及"改密必须真的吊销旧 token"。
func TestChangePassword(t *testing.T) {
	h, db := newTestServer(t)
	token := setupAdmin(t, h)

	const oldPass = "secret123"
	const newPass = "brand-new-pass"

	change := func(body string) *httptest.ResponseRecorder {
		return do(h, http.MethodPost, "/api/auth/password", token, body)
	}

	t.Run("未登录被 401 拒绝", func(t *testing.T) {
		w := do(h, http.MethodPost, "/api/auth/password", "", `{"oldPassword":"a","newPassword":"bbbbbb"}`)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("期望 401, 得到 %d", w.Code)
		}
	})

	// 旧密码错是 400 不是 401：前端的 authedFetch 把任何 401 当作会话过期并清 token，
	// 用 401 会让一次打错密码把手误升级成登出。这条断言就是钉住这个区分的。
	t.Run("旧密码错误被 400 拒绝（不是 401，避免前端误判会话过期）", func(t *testing.T) {
		w := change(`{"oldPassword":"wrong-pass","newPassword":"` + newPass + `"}`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("期望 400, 得到 %d (%s)", w.Code, w.Body.String())
		}
	})

	t.Run("新密码过短被 400 拒绝", func(t *testing.T) {
		w := change(`{"oldPassword":"` + oldPass + `","newPassword":"12345"}`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("期望 400, 得到 %d (%s)", w.Code, w.Body.String())
		}
	})

	t.Run("新旧密码相同被 400 拒绝", func(t *testing.T) {
		w := change(`{"oldPassword":"` + oldPass + `","newPassword":"` + oldPass + `"}`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("期望 400, 得到 %d (%s)", w.Code, w.Body.String())
		}
	})

	t.Run("非法 JSON 被 400 拒绝", func(t *testing.T) {
		w := change(`{`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("期望 400, 得到 %d", w.Code)
		}
	})

	t.Run("改密成功：旧 token 立即失效、新 token 立即可用", func(t *testing.T) {
		w := change(`{"oldPassword":"` + oldPass + `","newPassword":"` + newPass + `"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("期望 200, 得到 %d (%s)", w.Code, w.Body.String())
		}
		var body struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if body.Token == "" {
			t.Fatal("期望返回新 token")
		}
		// 新 token 必须马上能用 —— 否则前端拿到手就是 401。
		if w := do(h, http.MethodGet, "/api/athletes", body.Token, ""); w.Code != http.StatusOK {
			t.Fatalf("新 token 应可用, 得到 %d", w.Code)
		}
		// 改密前那枚 token 必须已吊销。即使 setup 与改密落在同一秒也要成立 ——
		// 这条就是钉住 iat 秒级精度下不留缝的那个断言。
		if w := do(h, http.MethodGet, "/api/athletes", token, ""); w.Code != http.StatusUnauthorized {
			t.Fatalf("旧 token 应被吊销, 得到 %d", w.Code)
		}

		t.Run("旧密码登录失败、新密码登录成功", func(t *testing.T) {
			if w := do(h, http.MethodPost, "/api/auth/login", "", `{"username":"admin","password":"`+oldPass+`"}`); w.Code != http.StatusUnauthorized {
				t.Fatalf("旧密码应登录失败, 得到 %d", w.Code)
			}
			w := do(h, http.MethodPost, "/api/auth/login", "", `{"username":"admin","password":"`+newPass+`"}`)
			if w.Code != http.StatusOK {
				t.Fatalf("新密码应登录成功, 得到 %d (%s)", w.Code, w.Body.String())
			}
		})

		t.Run("库里的 hash 真的变了", func(t *testing.T) {
			var u store.UserModel
			if err := db.Gorm().Where("username = ?", "admin").First(&u).Error; err != nil {
				t.Fatalf("读用户失败: %v", err)
			}
			if u.PasswordHash == "" {
				t.Fatal("PasswordHash 不应为空")
			}
			if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(newPass)); err != nil {
				t.Fatal("库里的 hash 应对应新密码")
			}
			if u.PasswordChangedAt == 0 {
				t.Fatal("PasswordChangedAt 应被写入")
			}
		})
	})
}

// TestParseTokenRevocationAfterPasswordChange 单独验证吊销规则本身。
//
// 为什么要单列：JWT 的 iat 只有秒级精度，所以 store.ChangePassword 的吊销比较是
// `passwordChangedAt > iat`，**与改密落在同一秒内签发的 token 无法区分**。
// 这个用例把 passwordChangedAt 显式推到未来 2 秒，从而确定性地覆盖"改密前的 token 失效"。
func TestParseTokenRevocationAfterPasswordChange(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "revoke.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := store.CreateUser(db.Gorm(), "admin", "secret123"); err != nil {
		t.Fatalf("创建管理员失败: %v", err)
	}
	token, err := store.IssueToken(db.Gorm(), "admin")
	if err != nil {
		t.Fatalf("签发 token 失败: %v", err)
	}

	t.Run("从未改密时 token 有效", func(t *testing.T) {
		if _, err := store.ParseToken(db.Gorm(), token); err != nil {
			t.Fatalf("期望有效, 得到 %v", err)
		}
	})

	t.Run("与改密落在同一秒签发的 token 也被吊销（不留永久有效的缝）", func(t *testing.T) {
		if _, err := store.ChangePassword(db.Gorm(), "admin", "secret123", "brand-new-pass"); err != nil {
			t.Fatalf("改密失败: %v", err)
		}
		// 上面那枚 token 是改密之前签的，iat <= passwordChangedAt 必然成立。
		if _, err := store.ParseToken(db.Gorm(), token); err == nil {
			t.Fatal("改密前签发的 token 应被吊销")
		}
	})

	t.Run("改密后新签的 token 立即可用（iat 推到改密后第一秒）", func(t *testing.T) {
		var u store.UserModel
		if err := db.Gorm().Where("username = ?", "admin").First(&u).Error; err != nil {
			t.Fatalf("读用户失败: %v", err)
		}
		fresh, err := store.IssueTokenAt(db.Gorm(), "admin", time.Unix(u.PasswordChangedAt+1, 0))
		if err != nil {
			t.Fatalf("签发失败: %v", err)
		}
		if _, err := store.ParseToken(db.Gorm(), fresh); err != nil {
			t.Fatalf("新 token 应可用, 得到 %v", err)
		}
	})

	t.Run("改密时间之后的 token 一律失效", func(t *testing.T) {
		// 把改密时间推到 2 秒后，任何 iat <= now 的 token 都早于它。
		if err := db.Gorm().Model(&store.UserModel{}).
			Where("username = ?", "admin").
			Update("password_changed_at", time.Now().Add(2*time.Second).Unix()).Error; err != nil {
			t.Fatalf("推后 passwordChangedAt 失败: %v", err)
		}
		if _, err := store.ParseToken(db.Gorm(), token); err == nil {
			t.Fatal("改密前签发的 token 应被吊销")
		}
	})
}
