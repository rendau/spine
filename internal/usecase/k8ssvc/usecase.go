package k8ssvc

import (
	"context"
	"fmt"
	"strings"

	"github.com/rendau/spine/internal/constant"
	svcModel "github.com/rendau/spine/internal/domain/svc/model"
	"github.com/rendau/spine/internal/errs"
	k8sModel "github.com/rendau/spine/internal/service/k8s/model"
)

type DiscoveredService struct {
	Namespace         string
	Name              string
	SuggestedAlias    string
	SuggestedHttpPort int32
	SuggestedGrpcPort int32
	Ports             []k8sModel.ClusterServicePort
	Registered        bool
	RegisteredSvcId   int64
	RegisteredAlias   string
}

type Usecase struct {
	k8sSvc     K8sDiscoveryI
	svcDom     SvcDomainI
	sessionSvc SessionServiceI
}

func New(k8sSvc K8sDiscoveryI, svcDom SvcDomainI, sessionSvc SessionServiceI) *Usecase {
	return &Usecase{
		k8sSvc:     k8sSvc,
		svcDom:     svcDom,
		sessionSvc: sessionSvc,
	}
}

func (u *Usecase) List(ctx context.Context, search, namespace string) (bool, []DiscoveredService, error) {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return false, nil, errs.NotAuthorized
	}
	if u.k8sSvc == nil || !u.k8sSvc.IsAvailable() {
		return false, nil, nil
	}

	clusterSvcs, err := u.k8sSvc.ListServices(ctx)
	if err != nil {
		return true, nil, fmt.Errorf("k8sSvc.ListServices: %w", err)
	}

	registered, _, err := u.svcDom.List(ctx, &svcModel.ListReq{})
	if err != nil {
		return true, nil, fmt.Errorf("svcDom.List: %w", err)
	}

	regByKey := make(map[string]*svcModel.Main, len(registered))
	takenAliases := make(map[string]bool, len(registered))
	for _, r := range registered {
		takenAliases[strings.ToLower(r.Alias)] = true
		if r.Kind == constant.SvcKindK8s {
			regByKey[strings.ToLower(r.K8sNamespace+"/"+r.K8sService)] = r
		}
	}

	q := strings.ToLower(strings.TrimSpace(search))
	nsFilter := strings.ToLower(strings.TrimSpace(namespace))

	out := make([]DiscoveredService, 0, len(clusterSvcs))
	for _, cs := range clusterSvcs {
		if nsFilter != "" && strings.ToLower(cs.Namespace) != nsFilter {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(cs.Namespace+"/"+cs.Name), q) {
			continue
		}

		httpPort, grpcPort := inferServicePorts(cs.Ports)
		alias := sanitizeAlias(cs.Name)
		if takenAliases[alias] {
			alias = sanitizeAlias(cs.Name + "-" + cs.Namespace)
		}

		item := DiscoveredService{
			Namespace:         cs.Namespace,
			Name:              cs.Name,
			SuggestedAlias:    alias,
			SuggestedHttpPort: httpPort,
			SuggestedGrpcPort: grpcPort,
			Ports:             cs.Ports,
		}

		if reg, ok := regByKey[strings.ToLower(cs.Namespace+"/"+cs.Name)]; ok {
			item.Registered = true
			item.RegisteredSvcId = reg.Id
			item.RegisteredAlias = reg.Alias
		}
		out = append(out, item)
	}

	return true, out, nil
}

func inferServicePorts(ports []k8sModel.ClusterServicePort) (httpPort, grpcPort int32) {
	for _, p := range ports {
		if strings.ToUpper(p.Protocol) != "TCP" {
			continue
		}
		name := strings.ToLower(p.Name)
		appProto := strings.ToLower(p.AppProtocol)

		isGRPC := strings.Contains(name, "grpc") || strings.Contains(appProto, "grpc") || p.Port == 5050 || p.Port == 9090 && strings.Contains(name, "rpc")
		isHTTP := strings.Contains(name, "http") || strings.Contains(name, "web") || strings.Contains(name, "api") || strings.Contains(appProto, "http") || p.Port == 80 || p.Port == 8080

		if isGRPC && grpcPort == 0 {
			grpcPort = p.Port
			continue
		}
		if isHTTP && httpPort == 0 {
			httpPort = p.Port
			continue
		}
	}

	// Если по имени/номеру не распознали, а TCP-порт единственный — предлагаем его как HTTP по умолчанию
	if httpPort == 0 && grpcPort == 0 {
		for _, p := range ports {
			if strings.ToUpper(p.Protocol) == "TCP" && p.Port != 3003 {
				httpPort = p.Port
				break
			}
		}
	}
	return httpPort, grpcPort
}

func sanitizeAlias(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(raw) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	res := strings.Trim(b.String(), "-")
	if len(res) > 63 {
		res = strings.Trim(res[:63], "-")
	}
	return res
}
