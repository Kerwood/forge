package kube

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

func TestDeleteProxyServices(t *testing.T) {
	var mu sync.Mutex
	var deletedIDs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Token secret" {
			http.Error(w, `{"message":"invalid token"}`, http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/reverse-proxies/services":
			err := json.NewEncoder(w).Encode([]proxyService{
				{ID: "1", Name: "k8s.banana.demo.whoami", Domain: "whoami.example.com"},
				{ID: "2", Name: "k8s.banana.apps.grafana", Domain: "grafana.example.com"},
				// Another cluster whose name starts with banana.
				{ID: "3", Name: "k8s.banana-2.demo.whoami", Domain: "whoami2.example.com"},
				// Made by hand in the dashboard.
				{ID: "4", Name: "gocron.example.com", Domain: "gocron.example.com"},
			})
			if err != nil {
				t.Error(err)
			}
		case r.Method == http.MethodDelete:
			mu.Lock()
			deletedIDs = append(deletedIDs, r.URL.Path[len("/api/reverse-proxies/services/"):])
			mu.Unlock()
			if r.URL.Path == "/api/reverse-proxies/services/2" {
				// Already gone.
				http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			}
		default:
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	deleted, err := deleteProxyServices(context.Background(), srv.Client(), srv.URL, "secret", proxyServicePrefix("banana"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(deletedIDs, []string{"1", "2"}) {
		t.Errorf("deleted IDs %v, want [1 2]: only banana's services", deletedIDs)
	}
	if len(deleted) != 2 {
		t.Errorf("reported %d deleted, want 2", len(deleted))
	}

	if _, err := deleteProxyServices(context.Background(), srv.Client(), srv.URL, "wrong", proxyServicePrefix("banana")); err == nil {
		t.Error("expected an error with a wrong token")
	}
}
