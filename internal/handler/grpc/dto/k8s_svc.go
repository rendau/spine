package dto

import (
	"github.com/samber/lo"

	k8sModel "github.com/rendau/spine/internal/service/k8s/model"
	usecaseK8sSvc "github.com/rendau/spine/internal/usecase/k8ssvc"
	proto "github.com/rendau/spine/pkg/proto/spine_v1"
)

func EncodeK8sSvcPort(v k8sModel.ClusterServicePort, _ int) *proto.K8SSvcPort {
	return &proto.K8SSvcPort{
		Name:        v.Name,
		Port:        v.Port,
		Protocol:    v.Protocol,
		AppProtocol: v.AppProtocol,
	}
}

func EncodeK8sSvcItem(v usecaseK8sSvc.DiscoveredService, _ int) *proto.K8SSvcItem {
	return &proto.K8SSvcItem{
		Namespace:         v.Namespace,
		Name:              v.Name,
		SuggestedAlias:    v.SuggestedAlias,
		SuggestedHttpPort: v.SuggestedHttpPort,
		SuggestedGrpcPort: v.SuggestedGrpcPort,
		Ports:             lo.Map(v.Ports, EncodeK8sSvcPort),
		Registered:        v.Registered,
		RegisteredSvcId:   v.RegisteredSvcId,
		RegisteredAlias:   v.RegisteredAlias,
	}
}
