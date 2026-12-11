package service

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	localConstant "github.com/rendau/spine/internal/service/k8s/service/constant"
	localModel "github.com/rendau/spine/internal/service/k8s/service/model"
)

type apiAuthConfig struct {
	baseURL   string
	tlsConfig *tls.Config
	tokenFn   func() string
}

func resolveAuthConfig(cfg Config) (*apiAuthConfig, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" {
		mode = localConstant.ModeAuto
	}
	if mode == localConstant.ModeDisabled {
		return nil, nil
	}

	if cfg.APIServerURL != "" {
		staticToken := cfg.BearerToken
		return &apiAuthConfig{
			baseURL:   strings.TrimRight(cfg.APIServerURL, "/"),
			tlsConfig: cfg.TLSConfig,
			tokenFn: func() string {
				return staticToken
			},
		}, nil
	}

	switch mode {
	case localConstant.ModeInCluster:
		return loadInClusterConfig()
	case localConstant.ModeKubeConfig:
		return loadKubeConfig(cfg.KubeConfigPath)
	default: // auto
		if ac, err := loadInClusterConfig(); err == nil && ac != nil {
			return ac, nil
		}
		if ac, err := loadKubeConfig(cfg.KubeConfigPath); err == nil && ac != nil {
			return ac, nil
		}
		return nil, nil
	}
}

func loadInClusterConfig() (*apiAuthConfig, error) {
	host := os.Getenv("KUBERNETES_SERVICE_HOST")
	port := os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, fmt.Errorf("not running in kubernetes cluster")
	}

	if _, err := os.Stat(localConstant.InClusterTokenPath); err != nil {
		return nil, fmt.Errorf("serviceaccount token not found: %w", err)
	}

	caBytes, err := os.ReadFile(localConstant.InClusterCAPath)
	if err != nil {
		return nil, fmt.Errorf("read in-cluster ca.crt: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caBytes) {
		return nil, fmt.Errorf("invalid in-cluster ca.crt")
	}

	return &apiAuthConfig{
		baseURL: "https://" + net.JoinHostPort(host, port),
		tlsConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    pool,
		},
		tokenFn: newCachedFileTokenReader(localConstant.InClusterTokenPath, time.Minute),
	}, nil
}

func loadKubeConfig(explicitPath string) (*apiAuthConfig, error) {
	path := strings.TrimSpace(explicitPath)
	if path == "" {
		path = strings.TrimSpace(os.Getenv("KUBECONFIG"))
		if idx := strings.IndexRune(path, os.PathListSeparator); idx >= 0 {
			path = path[:idx]
		}
	}
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return nil, fmt.Errorf("home dir unavailable")
		}
		path = filepath.Join(home, ".kube", "config")
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var kc localModel.KubeConfigFile
	if err = yaml.Unmarshal(raw, &kc); err != nil {
		return nil, fmt.Errorf("parse kubeconfig: %w", err)
	}
	if kc.CurrentContext == "" {
		return nil, fmt.Errorf("kubeconfig current-context is empty")
	}

	var ctxObj *localModel.KubeConfigContext
	for i := range kc.Contexts {
		if kc.Contexts[i].Name == kc.CurrentContext {
			ctxObj = &kc.Contexts[i].Context
			break
		}
	}
	if ctxObj == nil {
		return nil, fmt.Errorf("kubeconfig context %q not found", kc.CurrentContext)
	}

	var clusterObj *localModel.KubeConfigCluster
	for i := range kc.Clusters {
		if kc.Clusters[i].Name == ctxObj.Cluster {
			clusterObj = &kc.Clusters[i].Cluster
			break
		}
	}
	if clusterObj == nil || clusterObj.Server == "" {
		return nil, fmt.Errorf("kubeconfig cluster %q not found", ctxObj.Cluster)
	}

	var userObj *localModel.KubeConfigUser
	for i := range kc.Users {
		if kc.Users[i].Name == ctxObj.User {
			userObj = &kc.Users[i].User
			break
		}
	}

	baseDir := filepath.Dir(path)
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: clusterObj.InsecureSkipVerify,
	}

	if caPEM, caErr := readBytesOrFile(clusterObj.CertificateAuthorityData, clusterObj.CertificateAuthority, baseDir); caErr == nil && len(caPEM) > 0 {
		pool := x509.NewCertPool()
		if pool.AppendCertsFromPEM(caPEM) {
			tlsCfg.RootCAs = pool
		}
	}

	var tokenFn func() string
	if userObj != nil {
		certPEM, certErr := readBytesOrFile(userObj.ClientCertificateData, userObj.ClientCertificate, baseDir)
		keyPEM, keyErr := readBytesOrFile(userObj.ClientKeyData, userObj.ClientKey, baseDir)
		if certErr == nil && keyErr == nil && len(certPEM) > 0 && len(keyPEM) > 0 {
			cert, pairErr := tls.X509KeyPair(certPEM, keyPEM)
			if pairErr != nil {
				return nil, fmt.Errorf("kubeconfig x509 key pair: %w", pairErr)
			}
			tlsCfg.Certificates = []tls.Certificate{cert}
		}

		if userObj.Token != "" {
			tok := userObj.Token
			tokenFn = func() string { return tok }
		} else if userObj.TokenFile != "" {
			tf := userObj.TokenFile
			if !filepath.IsAbs(tf) {
				tf = filepath.Join(baseDir, tf)
			}
			tokenFn = newCachedFileTokenReader(tf, time.Minute)
		}
	}

	if tokenFn == nil {
		tokenFn = func() string { return "" }
	}

	return &apiAuthConfig{
		baseURL:   strings.TrimRight(clusterObj.Server, "/"),
		tlsConfig: tlsCfg,
		tokenFn:   tokenFn,
	}, nil
}

func readBytesOrFile(b64Data, filePath, baseDir string) ([]byte, error) {
	if b64Data != "" {
		return base64.StdEncoding.DecodeString(strings.TrimSpace(b64Data))
	}
	if filePath != "" {
		if !filepath.IsAbs(filePath) {
			filePath = filepath.Join(baseDir, filePath)
		}
		return os.ReadFile(filePath)
	}
	return nil, nil
}

func newCachedFileTokenReader(filePath string, ttl time.Duration) func() string {
	var mu sync.Mutex
	var cached string
	var expiresAt time.Time

	return func() string {
		mu.Lock()
		defer mu.Unlock()

		now := time.Now()
		if cached != "" && now.Before(expiresAt) {
			return cached
		}
		b, err := os.ReadFile(filePath)
		if err == nil {
			cached = strings.TrimSpace(string(b))
			expiresAt = now.Add(ttl)
		}
		return cached
	}
}
