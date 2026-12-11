package model

import (
	"encoding/json"

	"github.com/samber/lo"

	k8sModel "github.com/rendau/spine/internal/service/k8s/model"
)

type ListMeta struct {
	ResourceVersion string `json:"resourceVersion"`
}

type ObjectMeta struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace"`
	UID             string            `json:"uid"`
	ResourceVersion string            `json:"resourceVersion"`
	Labels          map[string]string `json:"labels"`
	OwnerReferences []OwnerReference  `json:"ownerReferences"`
}

type OwnerReference struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type WatchEventRep struct {
	Type   string          `json:"type"`
	Object json.RawMessage `json:"object"`
}

type StatusRep struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Reason  string `json:"reason"`
}

// Pods

type PodListRep struct {
	Metadata ListMeta     `json:"metadata"`
	Items    []PodItemRep `json:"items"`
}

type PodItemRep struct {
	Metadata ObjectMeta   `json:"metadata"`
	Spec     PodSpecRep   `json:"spec"`
	Status   PodStatusRep `json:"status"`
}

type PodSpecRep struct {
	HostNetwork bool `json:"hostNetwork"`
}

type PodStatusRep struct {
	PodIP  string     `json:"podIP"`
	PodIPs []PodIPRep `json:"podIPs"`
}

type PodIPRep struct {
	IP string `json:"ip"`
}

// EndpointSlices

type EndpointSliceListRep struct {
	Metadata ListMeta               `json:"metadata"`
	Items    []EndpointSliceItemRep `json:"items"`
}

type EndpointSliceItemRep struct {
	Metadata  ObjectMeta        `json:"metadata"`
	Endpoints []EndpointItemRep `json:"endpoints"`
	Ports     []EndpointPortRep `json:"ports"`
}

type EndpointPortRep struct {
	Name     *string `json:"name"`
	Port     *int32  `json:"port"`
	Protocol *string `json:"protocol"`
}

type EndpointItemRep struct {
	Addresses  []string              `json:"addresses"`
	Conditions EndpointConditionsRep `json:"conditions"`
}

type EndpointConditionsRep struct {
	Ready       *bool `json:"ready"`
	Terminating *bool `json:"terminating"`
}

// Services

type ServiceListRep struct {
	Metadata ListMeta         `json:"metadata"`
	Items    []ServiceItemRep `json:"items"`
}

type ServiceItemRep struct {
	Metadata ObjectMeta     `json:"metadata"`
	Spec     ServiceSpecRep `json:"spec"`
}

type ServiceSpecRep struct {
	Type      string           `json:"type"`
	ClusterIP string           `json:"clusterIP"`
	Ports     []ServicePortRep `json:"ports"`
}

type ServicePortRep struct {
	Name        string  `json:"name"`
	Port        int32   `json:"port"`
	Protocol    string  `json:"protocol"`
	AppProtocol *string `json:"appProtocol"`
}

func DecodeClusterService(v ServiceItemRep) k8sModel.ClusterService {
	return k8sModel.ClusterService{
		Namespace: v.Metadata.Namespace,
		Name:      v.Metadata.Name,
		Ports: lo.Map(v.Spec.Ports, func(p ServicePortRep, _ int) k8sModel.ClusterServicePort {
			proto := p.Protocol
			if proto == "" {
				proto = "TCP"
			}
			var appProto string
			if p.AppProtocol != nil {
				appProto = *p.AppProtocol
			}
			return k8sModel.ClusterServicePort{
				Name:        p.Name,
				Port:        p.Port,
				Protocol:    proto,
				AppProtocol: appProto,
			}
		}),
	}
}

// KubeConfig YAML

type KubeConfigFile struct {
	CurrentContext string                   `yaml:"current-context"`
	Clusters       []KubeConfigNamedCluster `yaml:"clusters"`
	Contexts       []KubeConfigNamedContext `yaml:"contexts"`
	Users          []KubeConfigNamedUser    `yaml:"users"`
}

type KubeConfigNamedCluster struct {
	Name    string            `yaml:"name"`
	Cluster KubeConfigCluster `yaml:"cluster"`
}

type KubeConfigCluster struct {
	Server                   string `yaml:"server"`
	CertificateAuthority     string `yaml:"certificate-authority"`
	CertificateAuthorityData string `yaml:"certificate-authority-data"`
	InsecureSkipVerify       bool   `yaml:"insecure-skip-tls-verify"`
}

type KubeConfigNamedContext struct {
	Name    string            `yaml:"name"`
	Context KubeConfigContext `yaml:"context"`
}

type KubeConfigContext struct {
	Cluster string `yaml:"cluster"`
	User    string `yaml:"user"`
}

type KubeConfigNamedUser struct {
	Name string         `yaml:"name"`
	User KubeConfigUser `yaml:"user"`
}

type KubeConfigUser struct {
	Token                 string `yaml:"token"`
	TokenFile             string `yaml:"tokenFile"`
	ClientCertificate     string `yaml:"client-certificate"`
	ClientCertificateData string `yaml:"client-certificate-data"`
	ClientKey             string `yaml:"client-key"`
	ClientKeyData         string `yaml:"client-key-data"`
}
