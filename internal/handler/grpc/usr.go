package grpc

import (
	"context"
	"fmt"

	"github.com/samber/lo"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/rendau/spine/internal/constant"
	"github.com/rendau/spine/internal/handler/grpc/dto"
	usecase "github.com/rendau/spine/internal/usecase/usr"
	"github.com/rendau/spine/pkg/proto/common"
	proto "github.com/rendau/spine/pkg/proto/spine_v1"
)

type Usr struct {
	proto.UnsafeUsrServiceServer
	usecase *usecase.Usecase
}

func NewUsr(uc *usecase.Usecase) *Usr {
	return &Usr{usecase: uc}
}

func (h *Usr) List(ctx context.Context, req *proto.UsrListReq) (*proto.UsrListRep, error) {
	items, tCount, err := h.usecase.List(ctx, dto.DecodeUsrListReq(req))
	if err != nil {
		return nil, err
	}
	return &proto.UsrListRep{
		PaginationInfo: &common.PaginationInfoSt{
			Page:       req.GetListParams().GetPage(),
			PageSize:   req.GetListParams().GetPageSize(),
			TotalCount: tCount,
		},
		Results: lo.Map(items, dto.EncodeUsrMain),
	}, nil
}

func (h *Usr) Get(ctx context.Context, req *proto.UsrGetReq) (*proto.UsrMain, error) {
	item, err := h.usecase.Get(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	return dto.EncodeUsrMain(item, 0), nil
}

func (h *Usr) Create(ctx context.Context, req *proto.UsrCreateReq) (*proto.UsrCreateRep, error) {
	newId, err := h.usecase.Create(ctx, dto.DecodeUsrCreateReq(req))
	if err != nil {
		return nil, err
	}
	return &proto.UsrCreateRep{Id: newId}, nil
}

func (h *Usr) Update(ctx context.Context, req *proto.UsrUpdateReq) (*emptypb.Empty, error) {
	if err := h.usecase.Update(ctx, req.GetId(), dto.DecodeUsrUpdateReq(req)); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

func (h *Usr) Delete(ctx context.Context, req *proto.UsrGetReq) (*emptypb.Empty, error) {
	if err := h.usecase.Delete(ctx, req.GetId()); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

func (h *Usr) Login(ctx context.Context, req *proto.UsrLoginReq) (*proto.UsrLoginRep, error) {
	token, err := h.usecase.Login(ctx, req.GetUsername(), req.GetPassword())
	if err != nil {
		return nil, err
	}

	if err = grpc.SetHeader(ctx, metadata.Pairs(constant.AuthCookieMdKey, token)); err != nil {
		return nil, fmt.Errorf("grpc.SetHeader: %w", err)
	}

	return &proto.UsrLoginRep{}, nil
}

func (h *Usr) Logout(ctx context.Context, _ *emptypb.Empty) (*emptypb.Empty, error) {
	if err := grpc.SetHeader(ctx, metadata.Pairs(constant.AuthCookieMdKey, "")); err != nil {
		return nil, fmt.Errorf("grpc.SetHeader: %w", err)
	}
	return &emptypb.Empty{}, nil
}

func (h *Usr) BootstrapStatus(ctx context.Context, _ *emptypb.Empty) (*proto.UsrBootstrapStatusRep, error) {
	canCreate, err := h.usecase.BootstrapStatus(ctx)
	if err != nil {
		return nil, err
	}
	return &proto.UsrBootstrapStatusRep{
		CanCreateFirstAdmin: canCreate,
	}, nil
}

func (h *Usr) GetProfile(ctx context.Context, _ *emptypb.Empty) (*proto.UsrMain, error) {
	item, err := h.usecase.GetProfile(ctx)
	if err != nil {
		return nil, err
	}
	return dto.EncodeUsrMain(item, 0), nil
}

func (h *Usr) UpdateProfile(ctx context.Context, req *proto.UsrUpdateProfileReq) (*emptypb.Empty, error) {
	if err := h.usecase.UpdateProfile(ctx, dto.DecodeUsrUpdateProfileReq(req)); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}
