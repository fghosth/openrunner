package store

import (
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const (
	secretKeyJWT   = "jwt_secret"
	tokenValidity  = 7 * 24 * time.Hour
	minPasswordLen = 6
)

// ErrUserExists 表示管理员已初始化。
// ErrUserExists 表示管理员已初始化。
var ErrUserExists = errors.New("管理员已存在")

// ErrWrongPassword 表示旧密码不对（API 层映射为 401，与"账密错误"同样不区分用户是否存在）。
var ErrWrongPassword = errors.New("旧密码错误")

// ValidationError 表示输入不满足领域规则（API 层映射为 400，不带内部细节）。
type ValidationError struct{ msg string }

func (e *ValidationError) Error() string { return e.msg }

// dummyHash 用于用户不存在时的等时 bcrypt 比对，抹平时序差。
var dummyHash = []byte("$2a$10$kDbrc2MUrOqHpAs3Jx4zre1VSDcyes9tztPY0VOuL3ygKFbKljhtq")

// NeedsSetup 报告是否尚未创建管理员（首次启动流程）。
func NeedsSetup(db *gorm.DB) (bool, error) {
	var count int64
	if err := db.Model(&UserModel{}).Count(&count).Error; err != nil {
		return false, err
	}
	return count == 0, nil
}

// CreateUser 创建管理员账号（仅首次 setup 允许，重复创建返回 ErrUserExists）。
func CreateUser(db *gorm.DB, username, password string) error {
	if username == "" {
		return &ValidationError{"用户名不能为空"}
	}
	if len(password) < minPasswordLen {
		return &ValidationError{fmt.Sprintf("密码至少 %d 位", minPasswordLen)}
	}
	var count int64
	if err := db.Model(&UserModel{}).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrUserExists
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return db.Create(&UserModel{Username: username, PasswordHash: string(hash)}).Error
}

// Authenticate 校验账密；无论失败原因，对外统一为"账密错误"（防账号枚举）。
func Authenticate(db *gorm.DB, username, password string) error {
	var u UserModel
	err := db.Where("username = ?", username).First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 等时防护：用户不存在也执行一次同成本 bcrypt 比对
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return errors.New("账密错误")
	}
	if err != nil {
		return err
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)); err != nil {
		return errors.New("账密错误")
	}
	return nil
}

// ChangePassword 校验旧密码后写入新密码，并把改密时间落到用户行上
// （ParseToken 据此吊销改密前签发的所有 token）。
//
// 为什么必须带吊销：JWT 无状态且有效期 7 天，只更新 hash 的话，
// 泄露的 token 在到期前照样能调所有业务端点 —— 改密就成了装饰品。
// 这里用"签发时间早于改密时间即失效"来做吊销，**不轮换 JWT 密钥**：
// store.JWTSecret 同时是平台凭证的加密密钥（见 api/platforms.go），
// 换密钥会让所有已保存的 Strava/Garmin 连接解密失败。
func ChangePassword(db *gorm.DB, username, oldPassword, newPassword string) (time.Time, error) {
	if len(newPassword) < minPasswordLen {
		return time.Time{}, &ValidationError{fmt.Sprintf("新密码至少 %d 位", minPasswordLen)}
	}
	if newPassword == oldPassword {
		return time.Time{}, &ValidationError{"新密码不能与旧密码相同"}
	}
	var u UserModel
	if err := db.Where("username = ?", username).First(&u).Error; err != nil {
		// 等时防护：用户不存在也执行一次同成本 bcrypt 比对（与 Authenticate 一致）
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(oldPassword))
		return time.Time{}, ErrWrongPassword
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(oldPassword)); err != nil {
		return time.Time{}, ErrWrongPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return time.Time{}, err
	}
	changedAt := time.Now().Unix()
	if err := db.Model(&UserModel{}).Where("id = ?", u.ID).Updates(map[string]any{
		"password_hash":       string(hash),
		"password_changed_at": changedAt,
	}).Error; err != nil {
		return time.Time{}, err
	}
	// 吊销规则是「iat <= passwordChangedAt 即失效」（见 ParseToken）。改密后新签的 token
	// 若用 time.Now()，iat 与改密落在同一秒，会被自己的规则判死 —— 所以返回值是
	// "改密后的第一秒"，调用方必须用它签新 token（IssueTokenAt）。
	return time.Unix(changedAt+1, 0), nil
}

// JWTSecret 读取（必要时生成）JWT 签名密钥。
func JWTSecret(db *gorm.DB) ([]byte, error) {
	var s SecretModel
	if err := db.Where("secret_key = ?", secretKeyJWT).First(&s).Error; err != nil {
		return nil, err
	}
	return hex.DecodeString(s.Value)
}

// SignToken 签发 HS256 JWT，subject 为用户名。
func SignToken(secret []byte, username string, exp time.Time) (string, error) {
	return signTokenAt(secret, username, exp, time.Now())
}

func signTokenAt(secret []byte, username string, exp, issued time.Time) (string, error) {
	claims := jwt.RegisteredClaims{
		Subject:   username,
		ExpiresAt: jwt.NewNumericDate(exp),
		IssuedAt:  jwt.NewNumericDate(issued),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(secret)
}

// IssueToken 按默认有效期签发登录 token。
// 注：签发端点（login/setup/password）的速率限制在 api 层（见 api/mux.go 的 rateLimitAuth），
// 这里不再重复限流。
func IssueToken(db *gorm.DB, username string) (string, error) {
	secret, err := JWTSecret(db)
	if err != nil {
		return "", err
	}
	return SignToken(secret, username, time.Now().Add(tokenValidity))
}

// IssueTokenAt 签发自定义 iat 的 token（默认有效期）。
// 改密后必须用它：吊销规则是「iat <= passwordChangedAt 即失效」，
// 用 time.Now() 签的新 token 与改密同秒，会被自己的规则判死。
func IssueTokenAt(db *gorm.DB, username string, issued time.Time) (string, error) {
	secret, err := JWTSecret(db)
	if err != nil {
		return "", err
	}
	return signTokenAt(secret, username, issued.Add(tokenValidity), issued)
}

// ParseToken 校验 token（签名 + 过期），返回用户名。
func ParseToken(db *gorm.DB, tokenStr string) (string, error) {
	secret, err := JWTSecret(db)
	if err != nil {
		return "", err
	}
	claims := &jwt.RegisteredClaims{}
	tok, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("意外签名算法 %v", t.Header["alg"])
		}
		return secret, nil
	})
	if err != nil || !tok.Valid {
		return "", fmt.Errorf("token 无效")
	}
	// 改密吊销：iat <= 最近一次改密时间即失效。
	// 用 <= 而不是 <：iat 只有秒级，若取 <，与改密落在同一秒签发的 token 会**永久**有效
	// （比较是一次性的，不是时间窗），那等于没吊销。代价是新 token 必须用
	// IssueTokenAt 把 iat 推到改密后的第一秒（见 ChangePassword 的返回值）。
	// 用户行不存在（或从未改密，0）时不吊销，保持既有行为。
	var u UserModel
	if err := db.Where("username = ?", claims.Subject).First(&u).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return "", err
		}
	} else if claims.IssuedAt != nil && u.PasswordChangedAt >= claims.IssuedAt.Unix() {
		return "", fmt.Errorf("token 已因改密失效")
	}
	return claims.Subject, nil
}

// SignExpiredTokenForTest 仅供测试：用真实密钥签一个指定过期时间（可为过去）的 token。
func SignExpiredTokenForTest(db *DB, exp time.Time) (string, error) {
	secret, err := JWTSecret(db.gorm)
	if err != nil {
		return "", err
	}
	return SignToken(secret, "admin", exp)
}
