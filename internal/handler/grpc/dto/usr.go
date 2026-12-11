package dto

import (
	"github.com/samber/lo"
	"google.golang.org/protobuf/types/known/timestamppb"

	domainModel "github.com/rendau/spine/internal/domain/usr/model"
	usecaseUsr "github.com/rendau/spine/internal/usecase/usr"
	proto "github.com/rendau/spine/pkg/proto/spine_v1"
)

func EncodeUsrMain(v *domainModel.Main, _ int) *proto.UsrMain {
	if v == nil {
		return nil
	}
	return &proto.UsrMain{
		Id:         v.Id,
		CreatedAt:  timestamppb.New(v.CreatedAt),
		ModifiedAt: timestamppb.New(v.ModifiedAt),
		Active:     v.Active,
		IsAdmin:    v.IsAdmin,
		Name:       v.Name,
		Username:   v.Username,
	}
}

func DecodeUsrListReq(v *proto.UsrListReq) *domainModel.ListReq {
	return &domainModel.ListReq{
		ListParams: DecodeListParams(v.GetListParams()),
		Active:     v.Active,
		Search:     v.Search,
		IDs:        lo.EmptyableToPtr(v.GetIds()),
	}
}

func DecodeUsrCreateReq(v *proto.UsrCreateReq) *domainModel.Edit {
	return &domainModel.Edit{
		Active:   v.Active,
		IsAdmin:  v.IsAdmin,
		Name:     v.Name,
		Username: v.Username,
		Password: v.Password,
	}
}

func DecodeUsrUpdateReq(v *proto.UsrUpdateReq) *domainModel.Edit {
	return &domainModel.Edit{
		Active:   v.Active,
		IsAdmin:  v.IsAdmin,
		Name:     v.Name,
		Username: v.Username,
		Password: v.Password,
	}
}

func DecodeUsrUpdateProfileReq(v *proto.UsrUpdateProfileReq) *usecaseUsr.UpdateProfileReq {
	return &usecaseUsr.UpdateProfileReq{
		Name:            v.Name,
		Password:        v.Password,
		CurrentPassword: v.CurrentPassword,
	}
}
