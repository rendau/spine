package grpc

import (
	"context"

	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/rendau/spine/internal/handler/grpc/dto"
	usecase "github.com/rendau/spine/internal/usecase/snapshot"
	proto "github.com/rendau/spine/pkg/proto/spine_v1"
)

type Snapshot struct {
	proto.UnsafeSnapshotServiceServer
	usecase *usecase.Usecase
}

func NewSnapshot(uc *usecase.Usecase) *Snapshot {
	return &Snapshot{usecase: uc}
}

func (h *Snapshot) GetVersion(ctx context.Context, _ *emptypb.Empty) (*proto.SnapshotVersionRep, error) {
	snap, err := h.usecase.Get(ctx)
	if err != nil {
		return nil, err
	}
	return &proto.SnapshotVersionRep{
		Version:     snap.Version,
		Hash:        snap.Hash,
		SpineDomain: h.usecase.SpineDomain(),
		GeneratedAt: timestamppb.New(snap.GeneratedAt),
	}, nil
}

func (h *Snapshot) Get(ctx context.Context, _ *emptypb.Empty) (*proto.SnapshotGetRep, error) {
	snap, err := h.usecase.Get(ctx)
	if err != nil {
		return nil, err
	}
	return dto.EncodeSnapshotGetRep(snap), nil
}
