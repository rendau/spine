package grpc

import (
	"context"

	"github.com/samber/lo"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/rendau/spine/internal/handler/grpc/dto"
	usecase "github.com/rendau/spine/internal/usecase/router"
	proto "github.com/rendau/spine/pkg/proto/spine_v1"
)

type Router struct {
	proto.UnsafeRouterServiceServer
	usecase *usecase.Usecase
}

func NewRouter(uc *usecase.Usecase) *Router {
	return &Router{usecase: uc}
}

func (h *Router) Heartbeat(ctx context.Context, req *proto.RouterHeartbeatReq) (*emptypb.Empty, error) {
	if err := h.usecase.Heartbeat(ctx, dto.DecodeRouterHeartbeatReq(req)); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

func (h *Router) Subscribe(_ *proto.RouterSubscribeReq, stream grpc.ServerStreamingServer[proto.RouterNotification]) error {
	ch, unsub := h.usecase.Subscribe(stream.Context())
	defer unsub()

	for {
		select {
		case <-stream.Context().Done():
			return nil
		case notif, ok := <-ch:
			if !ok {
				return nil
			}
			if err := stream.Send(&proto.RouterNotification{
				Type:            notif.Type,
				SnapshotVersion: notif.Version,
				SnapshotHash:    notif.Hash,
			}); err != nil {
				return err
			}
		}
	}
}

func (h *Router) List(ctx context.Context, _ *emptypb.Empty) (*proto.RouterListRep, error) {
	ver, hash, items, err := h.usecase.List(ctx)
	if err != nil {
		return nil, err
	}
	return &proto.RouterListRep{
		CurrentSnapshotVersion: ver,
		CurrentSnapshotHash:    hash,
		Results:                lo.Map(items, dto.EncodeRouterStateItem),
	}, nil
}
