package core

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net"
	"os"
	"runtime/debug"
	"strings"
	"time"

	otgrpc "github.com/opentracing-contrib/go-grpc"
	"github.com/opentracing/opentracing-go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	configCore "github.com/rendau/spine/internal/config/core"
	"github.com/rendau/spine/internal/errs"
	"github.com/rendau/spine/internal/infra/metrics"
	"github.com/rendau/spine/pkg/proto/common"
)

type SessionContextFunc func(ctx context.Context, token string) context.Context

type GrpcServer struct {
	name   string
	server *grpc.Server
}

func NewGrpcServer(name string, routerToken string, sessionCtxFn SessionContextFunc, register func(*grpc.Server)) *GrpcServer {
	tokenChk := newRouterTokenCheck(routerToken)

	interceptors := make([]grpc.UnaryServerInterceptor, 0, 7)
	interceptors = append(interceptors, GrpcInterceptorCtxWithoutCancel())
	interceptors = append(interceptors, GrpcInterceptorRecovery())
	interceptors = append(interceptors, tokenChk.unary())
	interceptors = append(interceptors, GrpcInterceptorError())
	if sessionCtxFn != nil {
		interceptors = append(interceptors, GrpcInterceptorSession(sessionCtxFn))
	}
	if configCore.Conf.WithTracing {
		interceptors = append(interceptors, GrpcInterceptorTracing())
	}
	if metrics.Enabled {
		interceptors = append(interceptors, GrpcInterceptorMetrics())
	}

	streamInterceptors := []grpc.StreamServerInterceptor{
		GrpcStreamInterceptorRecovery(),
		tokenChk.stream(),
	}

	server := grpc.NewServer(
		grpc.MaxSendMsgSize(math.MaxUint32),
		grpc.MaxRecvMsgSize(math.MaxUint32),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             5 * time.Second,
			PermitWithoutStream: true,
		}),
		grpc.ChainUnaryInterceptor(interceptors...),
		grpc.ChainStreamInterceptor(streamInterceptors...),
	)

	if register != nil {
		register(server)
	}

	reflection.Register(server)

	return &GrpcServer{
		name:   name,
		server: server,
	}
}

func (s *GrpcServer) Start() error {
	lis, err := net.Listen("tcp", ":"+configCore.Conf.GrpcPort)
	if err != nil {
		return fmt.Errorf("failed to listen grpc: %w", err)
	}
	go func() {
		err = s.server.Serve(lis)
		if err != nil {
			slog.Error(s.name+"-grpc-server stopped", "error", err)
			os.Exit(1)
		}
	}()
	slog.Info(s.name + "-grpc-server started " + lis.Addr().String())
	return nil
}

func (s *GrpcServer) Stop() {
	s.server.GracefulStop()
}

func GrpcInterceptorSession(sessionCtxFn SessionContextFunc) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if routerMethods[info.FullMethod] {
			return handler(ctx, req)
		}
		var token string
		if md, ok := metadata.FromIncomingContext(ctx); ok {
			if vals := md.Get("authorization"); len(vals) > 0 {
				raw := strings.TrimSpace(vals[0])
				if after, found := strings.CutPrefix(raw, "Bearer "); found {
					token = strings.TrimSpace(after)
				} else if after, found := strings.CutPrefix(raw, "bearer "); found {
					token = strings.TrimSpace(after)
				} else {
					token = raw
				}
			}
		}
		ctx = sessionCtxFn(ctx, token)
		return handler(ctx, req)
	}
}

func GrpcInterceptorCtxWithoutCancel() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		return handler(context.WithoutCancel(ctx), req)
	}
}

func GrpcInterceptorTracing() grpc.UnaryServerInterceptor {
	tracer := opentracing.GlobalTracer()

	return otgrpc.OpenTracingServerInterceptor(
		tracer,
		otgrpc.SpanDecorator(func(_ context.Context, span opentracing.Span, _ string, _, _ any, err error) {
			if err != nil {
				span.SetTag("error", true)
			}
		}),
	)
}

func GrpcInterceptorRecovery() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error(
					"Recovered from grpc panic",
					slog.Any("error", recovered),
					slog.String("fullMethod", info.FullMethod),
					slog.Any("recovery_stacktrace", string(debug.Stack())),
				)
				err = status.Error(codes.Internal, "internal server error")
			}
		}()

		return handler(ctx, req)
	}
}

func GrpcStreamInterceptorRecovery() grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error(
					"Recovered from grpc stream panic",
					slog.Any("error", recovered),
					slog.String("fullMethod", info.FullMethod),
					slog.Any("recovery_stacktrace", string(debug.Stack())),
				)
				err = status.Error(codes.Internal, "internal server error")
			}
		}()
		return handler(srv, ss)
	}
}

func GrpcInterceptorMetrics() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		start := time.Now()

		h, err := handler(ctx, req)

		responseStatus, code := "ok", "ok"
		if err != nil {
			responseStatus, code = "error", errs.Code(err)
		}

		metricRequestCounter.WithLabelValues("grpc", info.FullMethod, responseStatus, code).Inc()
		metricResponseDuration.WithLabelValues("grpc", info.FullMethod).Observe(time.Since(start).Seconds())

		return h, err
	}
}

func GrpcInterceptorError() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		h, err := handler(ctx, req)
		if err == nil {
			return h, nil
		}

		var ei *common.ErrorRep
		errStr := err.Error()

		if fullErr, ok := errs.AsErrFull(err); ok {
			errCode := errs.ServiceNA.Error()
			if fullErr.Err != nil {
				errCode = fullErr.Err.Error()
			}
			ei = &common.ErrorRep{
				Code:    errCode,
				Message: fullErr.Desc,
				Fields:  fullErr.Fields,
			}
		} else if baseErr, ok := errs.AsErr(err); ok {
			ei = &common.ErrorRep{
				Code:    baseErr.Error(),
				Message: errStr,
			}
		} else {
			ei = &common.ErrorRep{
				Code:    errs.ServiceNA.Error(),
				Message: errStr,
			}
		}

		errCode := errs.Code(err)
		level := slog.LevelInfo
		if errs.IsFailure(errCode) {
			level = slog.LevelError
		}
		slog.Log(
			ctx,
			level,
			"GRPC handler error",
			slog.String("error", errStr),
			slog.String("method", info.FullMethod),
		)

		grpcCode := codes.InvalidArgument
		switch errs.Err(errCode) {
		case errs.NotAuthorized:
			grpcCode = codes.Unauthenticated
		case errs.NoPermission:
			grpcCode = codes.PermissionDenied
		case errs.TooManyAttempts:
			grpcCode = codes.ResourceExhausted
		}

		st := status.New(grpcCode, errStr)
		stWithDetails, detailErr := st.WithDetails(ei)
		if detailErr != nil {
			slog.Error(
				"error while creating status with details",
				slog.String("error", errStr),
				slog.String("method", info.FullMethod),
			)
		} else {
			st = stWithDetails
		}

		return h, st.Err()
	}
}
