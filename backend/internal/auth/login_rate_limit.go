package auth

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// LoginRateLimiter keeps only per-IP failed-attempt timestamps and in-flight
// reservations. Credentials and request bodies are never retained.
type LoginRateLimiter struct {
	mu          sync.Mutex
	clients     map[string]*loginRateState
	maxAttempts int
	window      time.Duration
	trusted     []netip.Prefix
	stop        chan struct{}
	done        chan struct{}
}

type loginRateState struct {
	failures []time.Time
	inFlight int
	lastSeen time.Time
}

func NewLoginRateLimiter(maxAttempts int, window time.Duration, trusted []netip.Prefix) *LoginRateLimiter {
	if maxAttempts < 1 {
		maxAttempts = 5
	}
	if window <= 0 {
		window = 15 * time.Minute
	}
	l := &LoginRateLimiter{
		clients: make(map[string]*loginRateState), maxAttempts: maxAttempts,
		window: window, trusted: append([]netip.Prefix(nil), trusted...),
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	go l.cleanupLoop()
	return l
}

// Begin reserves a slot before authentication starts so concurrent requests
// from one IP cannot all pass the limit check at once.
func (l *LoginRateLimiter) Begin(r *http.Request) (string, time.Duration, bool) {
	ip := l.clientIP(r)
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.clients[ip]
	if state == nil {
		state = &loginRateState{}
		l.clients[ip] = state
	}
	l.pruneFailures(state, now)
	state.lastSeen = now
	if len(state.failures) >= l.maxAttempts {
		return ip, retryFor(state.failures[0], l.window, now), false
	}
	if len(state.failures)+state.inFlight >= l.maxAttempts {
		if len(state.failures) > 0 {
			return ip, retryFor(state.failures[0], l.window, now), false
		}
		return ip, time.Second, false
	}
	state.inFlight++
	return ip, 0, true
}

// Finish releases an in-flight reservation and records only failed credential
// checks. Successful authentication clears that IP's failed-attempt history.
func (l *LoginRateLimiter) Finish(ip string, failed, succeeded bool) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.clients[ip]
	if state == nil {
		return
	}
	if state.inFlight > 0 {
		state.inFlight--
	}
	state.lastSeen = now
	if succeeded {
		state.failures = nil
	} else if failed {
		l.pruneFailures(state, now)
		state.failures = append(state.failures, now)
	}
	if state.inFlight == 0 && len(state.failures) == 0 {
		delete(l.clients, ip)
	}
}

func (l *LoginRateLimiter) Close() {
	close(l.stop)
	<-l.done
}

func (l *LoginRateLimiter) cleanupLoop() {
	ticker := time.NewTicker(l.window)
	defer ticker.Stop()
	defer close(l.done)
	for {
		select {
		case <-ticker.C:
			l.cleanup(time.Now())
		case <-l.stop:
			return
		}
	}
}

func (l *LoginRateLimiter) cleanup(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for ip, state := range l.clients {
		l.pruneFailures(state, now)
		if state.inFlight == 0 && len(state.failures) == 0 {
			delete(l.clients, ip)
		}
	}
}

func (l *LoginRateLimiter) pruneFailures(state *loginRateState, now time.Time) {
	cutoff := now.Add(-l.window)
	firstValid := 0
	for firstValid < len(state.failures) && !state.failures[firstValid].After(cutoff) {
		firstValid++
	}
	if firstValid > 0 {
		state.failures = append(state.failures[:0], state.failures[firstValid:]...)
	}
}

func retryFor(oldest time.Time, window time.Duration, now time.Time) time.Duration {
	remaining := oldest.Add(window).Sub(now)
	if remaining < time.Second {
		return time.Second
	}
	return remaining
}

func (l *LoginRateLimiter) clientIP(r *http.Request) string {
	remote := parseClientIP(r.RemoteAddr)
	if !remote.IsValid() {
		return "unknown"
	}
	if !l.isTrusted(remote) {
		return remote.String()
	}
	// Walk the proxy chain from the nearest peer outward. The first address
	// not belonging to a configured trusted proxy is the client address.
	parts := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		candidate := parseClientIP(strings.TrimSpace(parts[i]))
		if !candidate.IsValid() {
			continue
		}
		if !l.isTrusted(candidate) {
			return candidate.String()
		}
		remote = candidate
	}
	return remote.String()
}

func parseClientIP(value string) netip.Addr {
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	value = strings.Trim(value, "[]")
	ip, err := netip.ParseAddr(value)
	if err != nil {
		return netip.Addr{}
	}
	return ip.Unmap()
}

func (l *LoginRateLimiter) isTrusted(ip netip.Addr) bool {
	for _, prefix := range l.trusted {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}
