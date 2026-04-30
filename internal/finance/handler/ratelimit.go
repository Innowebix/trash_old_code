package handler

import (
	"context"
	"sync"
	"time"

	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type tenantRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*tokenBucket
	rate    float64
	burst   int
}

type tokenBucket struct {
	tokens   float64
	lastTime time.Time
}

func newTenantRateLimiter(rate float64, burst int) *tenantRateLimiter {
	return &tenantRateLimiter{
		buckets: make(map[string]*tokenBucket),
		rate:    rate,
		burst:   burst,
	}
}

func (l *tenantRateLimiter) allow(tenantID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[tenantID]
	if !ok {
		b = &tokenBucket{tokens: float64(l.burst), lastTime: time.Now()}
		l.buckets[tenantID] = b
	}
	now := time.Now()
	elapsed := now.Sub(b.lastTime).Seconds()
	b.tokens += elapsed * l.rate
	if b.tokens > float64(l.burst) {
		b.tokens = float64(l.burst)
	}
	b.lastTime = now
	if b.tokens >= 1 {
		b.tokens--
		return true
	}
	return false
}

var tenantLimiter = newTenantRateLimiter(10, 20)

func UnaryRateLimitInterceptor(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID != "" && !tenantLimiter.allow(tenantID) {
		return nil, status.Error(codes.ResourceExhausted, "rate limit exceeded")
	}
	return handler(ctx, req)
}
