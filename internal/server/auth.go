package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	sessionCookieName = "agentavern_session"
	settingSecretKey  = "session_secret"
	sessionTTL        = 30 * 24 * time.Hour
)

func (s *Server) authMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.password == "" {
			c.Next()
			return
		}
		p := c.Request.URL.Path
		if p == "/api/health" || strings.HasPrefix(p, "/api/auth/") {
			c.Next()
			return
		}
		if !s.isAuthenticated(c) {
			writeErr(c, http.StatusUnauthorized, CodeUnauthorized, "请先输入访问密码登录")
			return
		}
		c.Next()
	}
}

func (s *Server) authStatus(c *gin.Context) {
	if s.password == "" {
		c.JSON(http.StatusOK, gin.H{"enabled": false, "authenticated": true})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"enabled":       true,
		"authenticated": s.isAuthenticated(c),
	})
}

func (s *Server) authLogin(c *gin.Context) {
	var req struct {
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求参数格式错误")
		return
	}
	if s.password != "" {
		if subtle.ConstantTimeCompare([]byte(req.Password), []byte(s.password)) != 1 {
			writeErr(c, http.StatusUnauthorized, CodeUnauthorized, "访问密码错误")
			return
		}
	}
	secret, err := s.getOrCreateSessionSecret(c.Request.Context())
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	exp := time.Now().Add(sessionTTL).Unix()
	token := signSessionToken(secret, exp)
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) authLogout(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) isAuthenticated(c *gin.Context) bool {
	cookie, err := c.Request.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	secret, err := s.getSessionSecretIfPresent(c.Request.Context())
	if err != nil || len(secret) == 0 {
		return false
	}
	return verifySessionToken(secret, cookie.Value, time.Now().Unix())
}

func (s *Server) getSessionSecretIfPresent(ctx context.Context) ([]byte, error) {
	s.secretMu.Lock()
	defer s.secretMu.Unlock()
	if len(s.secret) > 0 {
		return s.secret, nil
	}
	if s.store == nil {
		return nil, nil
	}
	raw, err := s.store.GetSetting(ctx, settingSecretKey)
	if errors.Is(err, gorm.ErrRecordNotFound) || strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	decoded, err := hex.DecodeString(strings.TrimSpace(raw))
	if err != nil || len(decoded) == 0 {
		return nil, nil
	}
	s.secret = decoded
	return s.secret, nil
}

func (s *Server) getOrCreateSessionSecret(ctx context.Context) ([]byte, error) {
	s.secretMu.Lock()
	defer s.secretMu.Unlock()
	if len(s.secret) > 0 {
		return s.secret, nil
	}
	if s.store != nil {
		raw, err := s.store.GetSetting(ctx, settingSecretKey)
		if err == nil && strings.TrimSpace(raw) != "" {
			if decoded, decErr := hex.DecodeString(strings.TrimSpace(raw)); decErr == nil && len(decoded) > 0 {
				s.secret = decoded
				return s.secret, nil
			}
		} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	if s.store != nil {
		if err := s.store.PutSetting(ctx, settingSecretKey, hex.EncodeToString(buf)); err != nil {
			return nil, err
		}
	}
	s.secret = buf
	return s.secret, nil
}

func signSessionToken(secret []byte, exp int64) string {
	expStr := strconv.FormatInt(exp, 10)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(expStr))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return expStr + "." + sig
}

func verifySessionToken(secret []byte, token string, nowUnix int64) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || exp <= nowUnix {
		return false
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(parts[0]))
	wantSig := mac.Sum(nil)
	return hmac.Equal(gotSig, wantSig)
}
