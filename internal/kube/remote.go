package kube

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/clientcmd"
)

// The console watches CiliumBGPNodeConfig in every workload cluster, with the
// kubeconfig CAPI stores in <cluster>-kubeconfig. Cilium creates one per node
// that runs BGP, and reports the state of each session in its status.
var bgpNodeConfigGVR = schema.GroupVersionResource{Group: "cilium.io", Version: "v2", Resource: "ciliumbgpnodeconfigs"}

// RemoteState is the state of the connection to a workload cluster.
type RemoteState string

const (
	// RemoteNone means there is no watch yet, before the control plane is up.
	RemoteNone       RemoteState = ""
	RemoteConnecting RemoteState = "connecting"
	RemoteConnected  RemoteState = "connected"
	// RemoteUnavailable means the API of the workload cluster can't be reached.
	RemoteUnavailable RemoteState = "unavailable"
)

// BGPPeerView is one BGP session of one node.
type BGPPeerView struct {
	Node        string
	Peer        string
	PeerAddress string
	LocalASN    int64
	PeerASN     int64
	// State is the session state, like established, active or idle. Empty
	// until Cilium reports it.
	State       string
	Established time.Time
}

// remotes manages one watch per workload cluster.
type remotes struct {
	k  *Kube
	mu sync.Mutex
	// By cluster name.
	watches map[string]*remote
}

type remote struct {
	cancel context.CancelFunc

	mu       sync.Mutex
	state    RemoteState
	err      string
	informer toolscache.SharedIndexInformer
}

func newRemotes(k *Kube) *remotes {
	return &remotes{k: k, watches: map[string]*remote{}}
}

// sync starts or stops the watch of a cluster to match its state.
func (r *remotes) sync(ctx context.Context, c *unstructured.Unstructured, deleted bool) {
	name := c.GetName()
	initialized, _, _ := unstructured.NestedBool(c.Object, "status", "initialization", "controlPlaneInitialized")
	want := !deleted && c.GetDeletionTimestamp() == nil && initialized

	r.mu.Lock()
	defer r.mu.Unlock()
	w, running := r.watches[name]
	switch {
	case want && !running:
		wctx, cancel := context.WithCancel(ctx)
		w = &remote{cancel: cancel, state: RemoteConnecting}
		r.watches[name] = w
		go r.run(wctx, name, w)
	case !want && running:
		w.cancel()
		delete(r.watches, name)
	}
}

// run connects to the workload cluster, and reconnects with a fresh
// kubeconfig if the connection fails, e.g. after CAPI rotated it.
func (r *remotes) run(ctx context.Context, name string, w *remote) {
	log := r.k.log.WithValues("cluster", name)
	for {
		err := r.watch(ctx, name, w)
		if ctx.Err() != nil {
			return
		}
		log.V(1).Info("workload cluster watch stopped, retrying", "error", err)
		w.mu.Lock()
		w.informer = nil // Don't show stale sessions while disconnected.
		w.mu.Unlock()
		w.set(RemoteUnavailable, err)
		r.k.publishCluster(name)
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}

// watch runs one connection until ctx is done, or the workload cluster
// rejects the credentials.
func (r *remotes) watch(ctx context.Context, name string, w *remote) error {
	kubeconfig, err := r.k.Secret(ctx, name+"-kubeconfig", "value")
	if err != nil {
		return fmt.Errorf("reading kubeconfig: %w", err)
	}
	cfg, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig)
	if err != nil {
		return fmt.Errorf("parsing kubeconfig: %w", err)
	}
	cfg.UserAgent = "capi-console"
	client, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return err
	}
	res := client.Resource(bgpNodeConfigGVR)

	// Wait until Cilium has created its CRDs, which is after the control plane is up.
	if err := r.probe(ctx, res); err != nil {
		return err
	}

	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	factory := dynamicinformer.NewDynamicSharedInformerFactory(client, 0)
	inf := factory.ForResource(bgpNodeConfigGVR).Informer()
	publish := func(any) {
		w.set(RemoteConnected, nil)
		r.k.publishCluster(name)
	}
	inf.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
		AddFunc:    publish,
		UpdateFunc: func(_, o any) { publish(o) },
		DeleteFunc: publish,
	})
	inf.SetWatchErrorHandler(func(_ *toolscache.Reflector, err error) {
		if w.set(RemoteUnavailable, err) {
			r.k.publishCluster(name)
		}
	})
	w.mu.Lock()
	w.informer = inf
	w.mu.Unlock()
	go inf.Run(wctx.Done())
	if !toolscache.WaitForCacheSync(wctx.Done(), inf.HasSynced) {
		return errors.New("watch did not sync")
	}
	w.set(RemoteConnected, nil)
	r.k.publishCluster(name)

	// The watch error handler notices a lost connection, but not when it
	// comes back with nothing changed. A cheap request every 20 seconds keeps
	// the state right, and notices rejected credentials.
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			err := r.probe(ctx, res)
			if apierrors.IsUnauthorized(err) || apierrors.IsForbidden(err) {
				return err
			}
			state := RemoteConnected
			if err != nil {
				state = RemoteUnavailable
			}
			if w.set(state, err) {
				r.k.publishCluster(name)
			}
		}
	}
}

func (r *remotes) probe(ctx context.Context, res dynamic.NamespaceableResourceInterface) error {
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := res.List(pctx, metav1.ListOptions{Limit: 1})
	if apierrors.IsNotFound(err) {
		return errors.New("Cilium is not installed yet")
	}
	return err
}

// set changes the state, and reports whether it changed.
func (w *remote) set(state RemoteState, err error) bool {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	changed := w.state != state || w.err != msg
	w.state, w.err = state, msg
	return changed
}

// peers returns the BGP sessions of a cluster, and the state of the connection.
func (r *remotes) peers(name string) ([]BGPPeerView, RemoteState, string) {
	r.mu.Lock()
	w := r.watches[name]
	r.mu.Unlock()
	if w == nil {
		return nil, RemoteNone, ""
	}
	w.mu.Lock()
	state, msg, inf := w.state, w.err, w.informer
	w.mu.Unlock()
	if inf == nil {
		return nil, state, msg
	}

	var peers []BGPPeerView
	for _, o := range inf.GetStore().List() {
		u, ok := o.(*unstructured.Unstructured)
		if !ok {
			continue
		}
		peers = append(peers, nodePeers(u)...)
	}
	sort.Slice(peers, func(i, j int) bool {
		if peers[i].Node != peers[j].Node {
			return peers[i].Node < peers[j].Node
		}
		return peers[i].Peer < peers[j].Peer
	})
	return peers, state, msg
}

// nodePeers reads the sessions of one CiliumBGPNodeConfig. Peers come from
// the spec, so they show up before Cilium reports their state in the status.
func nodePeers(u *unstructured.Unstructured) []BGPPeerView {
	type key struct{ instance, peer string }
	status := map[key]map[string]any{}
	instances, _, _ := unstructured.NestedSlice(u.Object, "status", "bgpInstances")
	for _, i := range instances {
		im, _ := i.(map[string]any)
		peers, _, _ := unstructured.NestedSlice(im, "peers")
		for _, p := range peers {
			pm, _ := p.(map[string]any)
			status[key{str2(im, "name"), str2(pm, "name")}] = pm
		}
	}

	var out []BGPPeerView
	instances, _, _ = unstructured.NestedSlice(u.Object, "spec", "bgpInstances")
	for _, i := range instances {
		im, _ := i.(map[string]any)
		localASN := int64Field(im, "localASN")
		peers, _, _ := unstructured.NestedSlice(im, "peers")
		for _, p := range peers {
			pm, _ := p.(map[string]any)
			v := BGPPeerView{
				Node:        u.GetName(),
				Peer:        str2(pm, "name"),
				PeerAddress: str2(pm, "peerAddress"),
				LocalASN:    localASN,
			}
			v.PeerASN = int64Field(pm, "peerASN")
			if s := status[key{str2(im, "name"), v.Peer}]; s != nil {
				v.State = str2(s, "peeringState")
				v.Established, _ = time.Parse(time.RFC3339, str2(s, "establishedTime"))
				// The status also has a routeCount, but Cilium 1.20 doesn't
				// update it when routes change, so it isn't shown.
			}
			out = append(out, v)
		}
	}
	return out
}

// int64Field reads a number, whether it was decoded as int64 (from the API
// server) or float64 (from plain JSON or YAML).
func int64Field(m map[string]any, field string) int64 {
	switch n := m[field].(type) {
	case int64:
		return n
	case float64:
		return int64(n)
	}
	return 0
}

func str2(m map[string]any, field string) string {
	s, _, _ := unstructured.NestedString(m, field)
	return s
}
