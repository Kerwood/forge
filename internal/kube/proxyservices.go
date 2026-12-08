package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// The NetBird proxy operator in each cluster names the reverse proxy services
// it creates k8s.<cluster>.<namespace>.<name>. When a cluster is deleted, the
// finalizers of its ProxyServices never run, since its VMs go first, so Forge
// deletes the cluster's services itself. Cluster names can't have dots, so
// the prefix matches exactly one cluster.

// proxyServicePrefix is the name prefix of a cluster's proxy services.
func proxyServicePrefix(cluster string) string {
	return "k8s." + cluster + "."
}

type proxyService struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Domain string `json:"domain"`
}

// cleanupProxyServices deletes a deleted cluster's NetBird reverse proxy
// services. It runs when the cluster is deleted, and again once the Cluster
// is gone, in case the operator recreated one while the VMs shut down. It
// does nothing without a NetBird API key.
func (k *Kube) cleanupProxyServices(cluster string) {
	if k.config.NetBird.APIKey == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	log := k.log.WithValues("cluster", cluster)
	deleted, err := deleteProxyServices(ctx, http.DefaultClient, k.config.NetBird.APIURL(), k.config.NetBird.APIKey, proxyServicePrefix(cluster))
	for _, s := range deleted {
		log.Info("deleted NetBird proxy service of deleted cluster", "service", s.Name, "domain", s.Domain)
	}
	if err != nil {
		log.Error(err, "cleaning up NetBird proxy services")
	}
}

// deleteProxyServices deletes the proxy services whose name has the prefix,
// and returns the ones it deleted.
func deleteProxyServices(ctx context.Context, hc *http.Client, apiURL, token, prefix string) ([]proxyService, error) {
	call := func(method, path string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, apiURL+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Token "+token)
		req.Header.Set("Accept", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		// A service that is already gone is fine.
		if method == http.MethodDelete && resp.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("NetBird API %s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(body)))
		}
		return body, nil
	}

	body, err := call(http.MethodGet, "/api/reverse-proxies/services")
	if err != nil {
		return nil, err
	}
	var services []proxyService
	if err := json.Unmarshal(body, &services); err != nil {
		return nil, fmt.Errorf("parsing NetBird proxy services: %w", err)
	}
	var deleted []proxyService
	for _, s := range services {
		if !strings.HasPrefix(s.Name, prefix) {
			continue
		}
		if _, err := call(http.MethodDelete, "/api/reverse-proxies/services/"+s.ID); err != nil {
			return deleted, err
		}
		deleted = append(deleted, s)
	}
	return deleted, nil
}
