package service

type DiscoveryI interface {
	ResolveCaller(remoteAddr string) (caller string, known bool)
	ResolveEndpoints(namespace, service string, servicePort int32) []string
	IsConnected() bool
}
