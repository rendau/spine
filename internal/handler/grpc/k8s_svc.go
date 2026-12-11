package grpc

import (
	"context"

	"github.com/samber/lo"

	"github.com/rendau/spine/internal/handler/grpc/dto"
	usecase "github.com/rendau/spine/internal/usecase/k8ssvc"
	proto "github.com/rendau/spine/pkg/proto/spine_v1"
)

type K8sSvc struct {
	proto.UnsafeK8SSvcServiceServer
	usecase *usecase.Usecase
}

func NewK8sSvc(uc *usecase.Usecase) *K8sSvc {
	return &K8sSvc{usecase: uc}
}

func (h *K8sSvc) List(ctx context.Context, req *proto.K8SSvcListReq) (*proto.K8SSvcListRep, error) {
	available, items, err := h.usecase.List(ctx, req.GetSearch(), req.GetNamespace())
	if err != nil {
		return nil, err
	}
	return &proto.K8SSvcListRep{
		K8SAvailable: available,
		Results:      lo.Map(items, dto.EncodeK8sSvcItem),
	}, nil
}
