package grpc

import (
	"context"

	"github.com/samber/lo"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/rendau/spine/internal/handler/grpc/dto"
	usecase "github.com/rendau/spine/internal/usecase/svc"
	"github.com/rendau/spine/pkg/proto/common"
	proto "github.com/rendau/spine/pkg/proto/spine_v1"
)

type Svc struct {
	proto.UnsafeSvcServiceServer
	usecase *usecase.Usecase
}

func NewSvc(uc *usecase.Usecase) *Svc {
	return &Svc{usecase: uc}
}

func (h *Svc) List(ctx context.Context, req *proto.SvcListReq) (*proto.SvcListRep, error) {
	items, tCount, err := h.usecase.List(ctx, dto.DecodeSvcListReq(req))
	if err != nil {
		return nil, err
	}
	return &proto.SvcListRep{
		PaginationInfo: &common.PaginationInfoSt{
			Page:       req.GetListParams().GetPage(),
			PageSize:   req.GetListParams().GetPageSize(),
			TotalCount: tCount,
		},
		Results:     lo.Map(items, dto.EncodeSvcMain),
		SpineDomain: h.usecase.SpineDomain(),
	}, nil
}

func (h *Svc) Get(ctx context.Context, req *proto.SvcGetReq) (*proto.SvcMain, error) {
	item, err := h.usecase.Get(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	return dto.EncodeSvcMain(item, 0), nil
}

func (h *Svc) Create(ctx context.Context, req *proto.SvcCreateReq) (*proto.SvcCreateRep, error) {
	newId, err := h.usecase.Create(ctx, dto.DecodeSvcCreateReq(req))
	if err != nil {
		return nil, err
	}
	return &proto.SvcCreateRep{Id: newId}, nil
}

func (h *Svc) Update(ctx context.Context, req *proto.SvcUpdateReq) (*emptypb.Empty, error) {
	if err := h.usecase.Update(ctx, req.GetId(), dto.DecodeSvcUpdateReq(req)); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

func (h *Svc) Delete(ctx context.Context, req *proto.SvcGetReq) (*emptypb.Empty, error) {
	if err := h.usecase.Delete(ctx, req.GetId()); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}
