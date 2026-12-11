package k8s

import (
	"context"

	k8sModel "github.com/rendau/spine/internal/service/k8s/model"
)

type Service interface {
	Start(ctx context.Context)
	Wait()
	IsAvailable() bool
	IsConnected() bool
	ResolveCaller(remoteAddr string) (caller string, known bool)
	ResolvePodIPs(namespace, service string) []string
	ResolveEndpoints(namespace, service string, servicePort int32) []string
	ListServices(ctx context.Context) ([]k8sModel.ClusterService, error)
}
