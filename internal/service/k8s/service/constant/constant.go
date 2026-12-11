package constant

const (
	InClusterTokenPath = "/var/run/secrets/kubernetes.io/serviceaccount/token"
	InClusterCAPath    = "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"

	ModeAuto       = "auto"
	ModeInCluster  = "incluster"
	ModeKubeConfig = "kubeconfig"
	ModeDisabled   = "disabled"

	LabelServiceName     = "kubernetes.io/service-name"
	LabelAppK8sName      = "app.kubernetes.io/name"
	LabelApp             = "app"
	LabelPodTemplateHash = "pod-template-hash"
)

var IgnoredSystemNamespaces = map[string]bool{
	"kube-system":        true,
	"kube-public":        true,
	"kube-node-lease":    true,
	"local-path-storage": true,
}
