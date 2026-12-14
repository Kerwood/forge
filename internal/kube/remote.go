package kube

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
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

	mu    sync.Mutex
	state RemoteState
	err   string
	// The running informers, by resource, or by a name of their own for a
	// second watch of the same resource. Nil while disconnected, so stale
	// data is never shown.
	informers map[string]toolscache.SharedIndexInformer
	// The client of the current connection, nil while disconnected.
	client dynamic.Interface
	// The Helm releases read so far, see release.
	releases map[string]*releaseEntry
}

var (
	nodeGVR  = schema.GroupVersionResource{Version: "v1", Resource: "nodes"}
	eventGVR = schema.GroupVersionResource{Version: "v1", Resource: "events"}
)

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
		w = &remote{cancel: cancel, state: RemoteConnecting, releases: map[string]*releaseEntry{}}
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
		w.informers = nil
		w.client = nil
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
	cfg.UserAgent = "forge"
	client, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return err
	}
	if err := probe(ctx, client.Resource(nodeGVR)); err != nil {
		return err
	}

	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w.mu.Lock()
	w.informers = map[string]toolscache.SharedIndexInformer{}
	w.client = client
	w.mu.Unlock()

	startAs := func(key string, f dynamicinformer.DynamicSharedInformerFactory, gvr schema.GroupVersionResource) error {
		inf := f.ForResource(gvr).Informer()
		publish := func(any) {
			w.set(RemoteConnected, nil)
			r.k.publishCluster(name)
		}
		if _, err := inf.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
			AddFunc:    publish,
			UpdateFunc: func(_, o any) { publish(o) },
			DeleteFunc: publish,
		}); err != nil {
			return fmt.Errorf("watching %s: %w", gvr.Resource, err)
		}
		if err := inf.SetWatchErrorHandler(func(_ *toolscache.Reflector, err error) {
			if w.set(RemoteUnavailable, err) {
				r.k.publishCluster(name)
			}
		}); err != nil {
			return fmt.Errorf("watching %s: %w", gvr.Resource, err)
		}
		go inf.Run(wctx.Done())
		if !toolscache.WaitForCacheSync(wctx.Done(), inf.HasSynced) {
			return fmt.Errorf("watch of %s did not sync", gvr.Resource)
		}
		w.mu.Lock()
		if w.informers != nil {
			w.informers[key] = inf
		}
		w.mu.Unlock()
		return nil
	}
	start := func(f dynamicinformer.DynamicSharedInformerFactory, gvr schema.GroupVersionResource) error {
		return startAs(gvr.String(), f, gvr)
	}

	all := dynamicinformer.NewDynamicSharedInformerFactory(client, 0)
	// Only warnings. Normal events are frequent and not interesting here.
	warnings := dynamicinformer.NewFilteredDynamicSharedInformerFactory(client, 0, metav1.NamespaceAll, func(o *metav1.ListOptions) {
		o.FieldSelector = "type=Warning"
	})
	if err := start(all, nodeGVR); err != nil {
		return err
	}
	if err := start(warnings, eventGVR); err != nil {
		return err
	}
	// The whoami demo's objects, by their label in its namespace.
	demo := dynamicinformer.NewFilteredDynamicSharedInformerFactory(client, 0, DemoNamespace, func(o *metav1.ListOptions) {
		o.LabelSelector = "app.kubernetes.io/name=" + demoName
	})
	if err := start(demo, deploymentGVR); err != nil {
		return err
	}
	// Hubble's relay and UI, see hubble.go.
	hubble := dynamicinformer.NewFilteredDynamicSharedInformerFactory(client, 0, "kube-system", func(o *metav1.ListOptions) {
		o.LabelSelector = "app.kubernetes.io/name in (hubble-relay,hubble-ui)"
	})
	if err := startAs(hubbleWatch, hubble, deploymentGVR); err != nil {
		return err
	}
	// The default Gateway's certificate, by name in the Gateway's namespace.
	gatewayCert := dynamicinformer.NewFilteredDynamicSharedInformerFactory(client, 0, GatewayNamespace, func(o *metav1.ListOptions) {
		o.FieldSelector = "metadata.name=" + GatewayName
	})
	// Kinds whose CRDs come after the control plane is up: Cilium's BGP
	// CRDs, the Gateway API CRDs Cilium's chart installs, and the
	// ProxyService of the NetBird proxy operator. Each watch starts once its
	// CRD exists, checked on every probe.
	optional := []struct {
		factory dynamicinformer.DynamicSharedInformerFactory
		gvr     schema.GroupVersionResource
		started bool
	}{
		{factory: all, gvr: bgpNodeConfigGVR},
		{factory: demo, gvr: gatewayGVR},
		{factory: demo, gvr: httpRouteGVR},
		{factory: demo, gvr: proxyServiceGVR},
		{factory: gatewayCert, gvr: certificateGVR},
	}
	startOptional := func() error {
		for i := range optional {
			o := &optional[i]
			if o.started {
				continue
			}
			if err := probe(ctx, client.Resource(o.gvr)); err != nil {
				if apierrors.IsNotFound(err) {
					continue
				}
				return err
			}
			o.started = true
			if err := start(o.factory, o.gvr); err != nil {
				return err
			}
		}
		return nil
	}
	if err := startOptional(); err != nil {
		return err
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
			err := probe(ctx, client.Resource(nodeGVR))
			if apierrors.IsUnauthorized(err) || apierrors.IsForbidden(err) {
				return err
			}
			if err == nil {
				err = startOptional()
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

func probe(ctx context.Context, res dynamic.NamespaceableResourceInterface) error {
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := res.List(pctx, metav1.ListOptions{Limit: 1})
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

// remoteData is what the console shows from a workload cluster.
type remoteData struct {
	State    RemoteState
	Error    string
	Peers    []BGPPeerView
	Nodes    map[string]NodeCapacity
	Warnings []EventView
	Demo     DemoView
	// GatewayCert is the default Gateway's certificate, nil until there is one.
	GatewayCert *CertView
	// Whether Hubble's relay or UI exist, and whether both run.
	HubbleRunning, HubbleReady bool
}

// client returns the client of a workload cluster's current connection, or
// nil when it isn't connected.
func (r *remotes) client(name string) dynamic.Interface {
	r.mu.Lock()
	w := r.watches[name]
	r.mu.Unlock()
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.client
}

// data returns the current data of a cluster's workload cluster.
func (r *remotes) data(name string) remoteData {
	r.mu.Lock()
	w := r.watches[name]
	r.mu.Unlock()
	if w == nil {
		return remoteData{State: RemoteNone}
	}
	w.mu.Lock()
	d := remoteData{State: w.state, Error: w.err}
	infs := map[string]toolscache.SharedIndexInformer{}
	for k, v := range w.informers {
		infs[k] = v
	}
	w.mu.Unlock()

	listAs := func(key string, fn func(*unstructured.Unstructured)) {
		if inf, ok := infs[key]; ok {
			for _, o := range inf.GetStore().List() {
				if u, ok := o.(*unstructured.Unstructured); ok {
					fn(u)
				}
			}
		}
	}
	list := func(gvr schema.GroupVersionResource, fn func(*unstructured.Unstructured)) {
		listAs(gvr.String(), fn)
	}
	list(bgpNodeConfigGVR, func(u *unstructured.Unstructured) { d.Peers = append(d.Peers, nodePeers(u)...) })
	sort.Slice(d.Peers, func(i, j int) bool {
		if d.Peers[i].Node != d.Peers[j].Node {
			return d.Peers[i].Node < d.Peers[j].Node
		}
		return d.Peers[i].Peer < d.Peers[j].Peer
	})
	d.Nodes = map[string]NodeCapacity{}
	list(nodeGVR, func(u *unstructured.Unstructured) { d.Nodes[u.GetName()] = nodeCapacity(u) })
	list(eventGVR, func(u *unstructured.Unstructured) { d.Warnings = append(d.Warnings, eventView(u)) })
	var deployments, gateways, proxies, routes []*unstructured.Unstructured
	list(deploymentGVR, func(u *unstructured.Unstructured) { deployments = append(deployments, u) })
	list(gatewayGVR, func(u *unstructured.Unstructured) { gateways = append(gateways, u) })
	list(proxyServiceGVR, func(u *unstructured.Unstructured) { proxies = append(proxies, u) })
	list(httpRouteGVR, func(u *unstructured.Unstructured) { routes = append(routes, u) })
	var hubble []*unstructured.Unstructured
	listAs(hubbleWatch, func(u *unstructured.Unstructured) { hubble = append(hubble, u) })
	d.HubbleRunning, d.HubbleReady = hubbleState(hubble)
	list(certificateGVR, func(u *unstructured.Unstructured) {
		c := certView(u)
		d.GatewayCert = &c
	})
	d.Demo = demoView(deployments, gateways, proxies, routes)
	sort.Slice(d.Warnings, func(i, j int) bool { return d.Warnings[i].Time.After(d.Warnings[j].Time) })
	return d
}

// NodeCapacity is what a node offers to pods: allocatable CPU and memory,
// after what the system reserves, and the most pods it runs.
type NodeCapacity struct {
	CPU     string
	Memory  string
	MaxPods string
}

func nodeCapacity(u *unstructured.Unstructured) NodeCapacity {
	q := func(field string) (resource.Quantity, bool) {
		s, _, _ := unstructured.NestedString(u.Object, "status", "allocatable", field)
		v, err := resource.ParseQuantity(s)
		return v, err == nil && s != ""
	}
	var c NodeCapacity
	if v, ok := q("cpu"); ok {
		c.CPU = strconv.FormatFloat(float64(v.MilliValue())/1000, 'f', -1, 64)
	}
	if v, ok := q("memory"); ok {
		c.Memory = fmt.Sprintf("%.1f GB", float64(v.Value())/(1<<30))
	}
	if v, ok := q("pods"); ok {
		c.MaxPods = v.String()
	}
	return c
}

// EventView is a Warning event in the workload cluster.
type EventView struct {
	Time      time.Time
	Namespace string
	Kind      string
	Name      string
	Reason    string
	Message   string
	Count     int64
}

func eventView(u *unstructured.Unstructured) EventView {
	e := EventView{
		Namespace: str(u, "involvedObject", "namespace"),
		Kind:      str(u, "involvedObject", "kind"),
		Name:      str(u, "involvedObject", "name"),
		Reason:    str(u, "reason"),
		Message:   strings.TrimSpace(str(u, "message")),
		Count:     num(u, "count"),
	}
	// Newer components only fill in some of the time fields.
	for _, f := range [][]string{{"series", "lastObservedTime"}, {"lastTimestamp"}, {"eventTime"}, {"firstTimestamp"}} {
		if t, err := time.Parse(time.RFC3339Nano, str(u, f...)); err == nil {
			e.Time = t
			break
		}
	}
	if e.Time.IsZero() {
		e.Time = u.GetCreationTimestamp().Time
	}
	if n := num(u, "series", "count"); n > e.Count {
		e.Count = n
	}
	return e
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
