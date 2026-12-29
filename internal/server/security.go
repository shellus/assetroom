// Package server 实现 assetroom 的 HTTP 路由、鉴权、限流、公开引导与内嵌 Web 管理后台。
package server

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	AdminCookieName = "assetroom_admin"
	AdminSessionTTL = 7 * 24 * time.Hour
	authMaxPerMin   = 15
)

// RateLimiter 仅对鉴权失败按来源 IP 限流（15 次/分钟）。
// 携带合法环境授权码或有效管理员会话 Cookie 的正常请求先查哈希通过，不会被共享源 IP 下的他人失败计数误伤。
type RateLimiter struct {
	now   func() time.Time
	mu    sync.Mutex
	fails map[string][]time.Time
}

func NewRateLimiter(nowFn func() time.Time) *RateLimiter {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &RateLimiter{
		now:   nowFn,
		fails: make(map[string][]time.Time),
	}
}

func pruneTimestamps(list []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for i < len(list) && !list[i].After(cutoff) {
		i++
	}
	if i == 0 {
		return list
	}
	return append([]time.Time(nil), list[i:]...)
}

// AllowAttempt 检查当前 IP 的近期鉴权失败是否已达阈值（用于高开销 bcrypt 登录校验前）。
func (rl *RateLimiter) AllowAttempt(ip string) (bool, time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := rl.now()
	cutoff := now.Add(-time.Minute)
	list := pruneTimestamps(rl.fails[ip], cutoff)
	if len(list) == 0 {
		delete(rl.fails, ip)
		return true, 0
	}
	rl.fails[ip] = list
	if len(list) >= authMaxPerMin {
		retry := list[0].Add(time.Minute).Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		return false, retry
	}
	return true, 0
}

// RecordFailureAndCheck 记录一次无效凭证失败；若已超阈值则返回 rateLimited=true 与建议等待时长。
func (rl *RateLimiter) RecordFailureAndCheck(ip string) (rateLimited bool, retryAfter time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := rl.now()
	cutoff := now.Add(-time.Minute)
	list := pruneTimestamps(rl.fails[ip], cutoff)
	list = append(list, now)
	rl.fails[ip] = list
	if len(list) > authMaxPerMin {
		retry := list[0].Add(time.Minute).Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		return true, retry
	}
	return false, 0
}

func isTrustedProxy(addr netip.Addr, trusted []netip.Prefix) bool {
	if !addr.IsValid() || len(trusted) == 0 {
		return false
	}
	addr = addr.Unmap()
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func parseRemoteAddr(remoteAddr string) netip.Addr {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		host = strings.TrimSpace(remoteAddr)
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap()
}

// ClientIP 根据 trusted_proxies 提取客户端地址；不信任非授信连接伪造的转发头。
func ClientIP(r *http.Request, trusted []netip.Prefix) string {
	remote := parseRemoteAddr(r.RemoteAddr)
	if !remote.IsValid() {
		return r.RemoteAddr
	}
	if !isTrustedProxy(remote, trusted) {
		return remote.String()
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			a, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
			if err != nil {
				continue
			}
			a = a.Unmap()
			if !isTrustedProxy(a, trusted) {
				return a.String()
			}
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if a, err := netip.ParseAddr(xri); err == nil {
			return a.Unmap().String()
		}
	}
	return remote.String()
}

func isHTTPSRequest(r *http.Request, trusted []netip.Prefix) bool {
	if r.TLS != nil {
		return true
	}
	remote := parseRemoteAddr(r.RemoteAddr)
	if isTrustedProxy(remote, trusted) {
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
			return true
		}
	}
	return false
}

func effectiveRequestHost(r *http.Request, trusted []netip.Prefix) string {
	remote := parseRemoteAddr(r.RemoteAddr)
	if isTrustedProxy(remote, trusted) {
		if xfh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xfh != "" {
			if idx := strings.Index(xfh, ","); idx >= 0 {
				xfh = strings.TrimSpace(xfh[:idx])
			}
			if xfh != "" {
				return strings.ToLower(xfh)
			}
		}
	}
	return strings.ToLower(strings.TrimSpace(r.Host))
}

func effectiveBaseURL(r *http.Request, trusted []netip.Prefix) string {
	scheme := "http"
	if isHTTPSRequest(r, trusted) {
		scheme = "https"
	}
	host := effectiveRequestHost(r, trusted)
	if host == "" {
		return "https://assetroom.example.com"
	}
	return scheme + "://" + host
}

func isWriteMethod(m string) bool {
	switch m {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// CheckOrigin 校验写操作 Origin 头；Cookie 鉴权接口强制要求携带与当前 Host 一致的 Origin。
func CheckOrigin(r *http.Request, trusted []netip.Prefix, requireOrigin bool) bool {
	if !isWriteMethod(r.Method) {
		return true
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return !requireOrigin
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	reqHost := effectiveRequestHost(r, trusted)
	if reqHost == "" {
		return false
	}
	return strings.EqualFold(u.Host, reqHost)
}

func setAdminCookie(w http.ResponseWriter, r *http.Request, trusted []netip.Prefix, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     AdminCookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r, trusted),
		MaxAge:   maxAge,
	})
}

func clearAdminCookie(w http.ResponseWriter, r *http.Request, trusted []netip.Prefix) {
	http.SetCookie(w, &http.Cookie{
		Name:     AdminCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r, trusted),
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
}
