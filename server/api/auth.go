package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/fghosth/openrunner/server/store"
	"gorm.io/gorm"
)

// handleAuthStatus 报告首次启动状态（公开端点）。
func handleAuthStatus(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		needsSetup, err := store.NeedsSetup(db)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "查询失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"needsSetup": needsSetup})
	}
}

// handleAuthSetup 创建管理员账号（仅首次；重复返回 409）。
func handleAuthSetup(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "非法请求体")
			return
		}
		if err := store.CreateUser(db, body.Username, body.Password); err != nil {
			var ve *store.ValidationError
			switch {
			case errors.Is(err, store.ErrUserExists):
				writeError(w, http.StatusConflict, "管理员已初始化")
			case errors.As(err, &ve):
				writeError(w, http.StatusBadRequest, ve.Error())
			default:
				writeError(w, http.StatusInternalServerError, "创建失败")
			}
			return
		}
		token, err := store.IssueToken(db, body.Username)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "签发 token 失败")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"token": token})
	}
}

// handleAuthLogin 校验账密并签发 token（公开端点）。
func handleAuthLogin(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "非法请求体")
			return
		}
		if err := store.Authenticate(db, body.Username, body.Password); err != nil {
			writeError(w, http.StatusUnauthorized, "账密错误")
			return
		}
		token, err := store.IssueToken(db, body.Username)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "签发 token 失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"token": token})
	}
}

// handleAuthChangePassword 修改当前登录账号的密码（POST /api/auth/password）。
//
// 用户名从 token 里取（requireAuth 注入 context），不从 body 读 —— 改的是"我自己的"密码。
// 成功后返回一枚新 token：改密会吊销此前签发的所有 token，包括当前这枚，
// 所以前端必须用返回值替换 localStorage 里的凭证，否则下一次请求就 401。
func handleAuthChangePassword(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		username, ok := userFromRequest(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "缺少凭证")
			return
		}
		var body struct {
			OldPassword string `json:"oldPassword"`
			NewPassword string `json:"newPassword"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "非法请求体")
			return
		}
		notBefore, err := store.ChangePassword(db, username, body.OldPassword, body.NewPassword)
		if err != nil {
			var ve *store.ValidationError
			switch {
			// 旧密码错 → 400 而不是 401。
			// web/src/api.ts 的 authedFetch 把**任何** 401 当作"会话过期"：清 token 并把用户踢回登录页。
			// 打错当前密码时会话本身是好的，用 401 会让一次手误就把人登出。
			case errors.Is(err, store.ErrWrongPassword):
				writeError(w, http.StatusBadRequest, "旧密码错误")
			case errors.As(err, &ve):
				writeError(w, http.StatusBadRequest, ve.Error())
			default:
				writeError(w, http.StatusInternalServerError, "修改失败")
			}
			return
		}
		// 新 token 的 iat 必须晚于改密时间，否则会被自己的吊销规则判死。
		token, err := store.IssueTokenAt(db, username, notBefore)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "签发 token 失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"token": token})
	}
}

// ctxKeyUser 是 requireAuth 注入的用户名在 context 里的键。
type ctxKeyUser struct{}

func userFromRequest(r *http.Request) (string, bool) {
	name, ok := r.Context().Value(ctxKeyUser{}).(string)
	return name, ok && name != ""
}

// requireAuth 包裹需要登录的业务端点：校验 Bearer JWT，并把用户名注入 context。
func requireAuth(db *gorm.DB, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		token, ok := strings.CutPrefix(auth, "Bearer ")
		if !ok || token == "" {
			writeError(w, http.StatusUnauthorized, "缺少凭证")
			return
		}
		username, err := store.ParseToken(db, token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "凭证无效或已过期")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKeyUser{}, username)))
	}
}
