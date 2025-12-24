package k8s

import (
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// configureRateLimits sets reasonable rate limits and timeouts for the client.
func configureRateLimits(config *rest.Config) {
	// Increase QPS and Burst to avoid rate limiting issues
	config.QPS = 50
	config.Burst = 100
	config.Timeout = 30 * time.Second
}

// NewInClusterClient creates a Kubernetes client using in-cluster configuration.
func NewInClusterClient() (kubernetes.Interface, error) {
	config, err := rest.InClusterConfig()
	if err != nil {
		return nil, err
	}
	configureRateLimits(config)
	return kubernetes.NewForConfig(config)
}

// NewClientFromKubeconfig creates a Kubernetes client from a kubeconfig file.
func NewClientFromKubeconfig(kubeconfigPath string) (kubernetes.Interface, error) {
	config, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	if err != nil {
		return nil, err
	}
	configureRateLimits(config)
	return kubernetes.NewForConfig(config)
}
