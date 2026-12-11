package core

import (
	"context"
	"crypto/subtle"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/rendau/spine/internal/constant"
	"github.com/rendau/spine/pkg/proto/spine_v1"
)

var routerMethods = map[string]bool{
	spine_v1.SnapshotService_Get_FullMethodName:     true,
	spine_v1.RouterService_Heartbeat_FullMethodName: true,
	spine_v1.RouterService_Subscribe_FullMethodName: true,
}

var errRouterToken = status.Error(codes.Unauthenticated, "router token required")

type routerTokenCheck struct {
	token []byte
}

func newRouterTokenCheck(token string) *routerTokenCheck {
	return &routerTokenCheck{token: []byte(token)}
}

func (c *routerTokenCheck) allowed(ctx context.Context, fullMethod string) bool {
	if len(c.token) == 0 || !routerMethods[fullMethod] {
		return true
	}
	md, _ := metadata.FromIncomingContext(ctx)
	values := md.Get(constant.RouterTokenMetadataKey)
	return len(values) == 1 && subtle.ConstantTimeCompare([]byte(values[0]), c.token) == 1
}

func (c *routerTokenCheck) unary() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if !c.allowed(ctx, info.FullMethod) {
			return nil, errRouterToken
		}
		return handler(ctx, req)
	}
}

func (c *routerTokenCheck) stream() grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if !c.allowed(ss.Context(), info.FullMethod) {
			return errRouterToken
		}
		return handler(srv, ss)
	}
}
