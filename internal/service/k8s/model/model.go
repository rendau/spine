package model

// Контрактные модели модуля k8s (чистые, без тегов сериализации)

type ClusterService struct {
	Namespace string
	Name      string
	Ports     []ClusterServicePort
}

type ClusterServicePort struct {
	Name        string
	Port        int32
	Protocol    string
	AppProtocol string
}
