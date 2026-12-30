// Package web serves the console: server-rendered pages with htmx, and a
// server-sent events stream that pushes re-rendered fragments when the CAPI
// resources change.
package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/go-logr/logr"

	"github.com/kerwood/forge/internal/broker"
	"github.com/kerwood/forge/internal/config"
	"github.com/kerwood/forge/internal/kube"
	"github.com/kerwood/forge/internal/web/views"
	"sigs.k8s.io/yaml"
)

//go:embed static
var staticFiles embed.FS

type Server struct {
	kube   *kube.Kube
	broker *broker.Broker
	config config.Config
	log    logr.Logger
}

func New(k *kube.Kube, b *broker.Broker, cfg config.Config, log logr.Logger) *Server {
	return &Server{kube: k, broker: b, config: cfg, log: log}
}

func (s *Server) Handler() http.Handler {
	static, _ := fs.Sub(staticFiles, "static")
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/static/favicon.svg", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") })

	mux.HandleFunc("GET /{$}", s.listClusters)
	mux.HandleFunc("GET /settings", s.settings)
	mux.HandleFunc("GET /clusters/new", s.newCluster)
	mux.HandleFunc("GET /clusters/new/workers", s.workersField)
	mux.HandleFunc("POST /clusters", s.createCluster)
	mux.HandleFunc("GET /clusters/{name}", s.showCluster)
	mux.HandleFunc("POST /clusters/{name}/delete", s.deleteCluster)
	mux.HandleFunc("GET /clusters/{name}/scale/form", s.scaleForm)
	mux.HandleFunc("POST /clusters/{name}/scale", s.scaleWorkers)
	mux.HandleFunc("GET /clusters/{name}/upgrade/form", s.upgradeForm)
	mux.HandleFunc("POST /clusters/{name}/upgrade", s.upgrade)
	mux.HandleFunc("GET /clusters/{name}/hubble/form", s.hubbleForm)
	mux.HandleFunc("POST /clusters/{name}/hubble", s.setHubble)
	mux.HandleFunc("GET /clusters/{name}/oidc/form", s.oidcForm)
	mux.HandleFunc("POST /clusters/{name}/oidc", s.setOIDC)
	mux.HandleFunc("GET /clusters/{name}/ha/form", s.haForm)
	mux.HandleFunc("POST /clusters/{name}/ha", s.setHA)
	mux.HandleFunc("GET /clusters/{name}/demo/form", s.demoForm)
	mux.HandleFunc("POST /clusters/{name}/demo", s.deployDemo)
	mux.HandleFunc("POST /clusters/{name}/demo/remove", s.removeDemo)
	mux.HandleFunc("GET /clusters/{name}/kubeconfig", s.download("kubeconfig", "value"))
	mux.HandleFunc("GET /clusters/{name}/talosconfig", s.download("talosconfig", "talosconfig"))
	mux.HandleFunc("GET /events", s.events)
	return mux
}

func (s *Server) listClusters(w http.ResponseWriter, r *http.Request) {
	clusters, err := s.kube.Clusters(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	usage, err := s.kube.SlotUsage(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, r, views.ClustersPage(clusters, usage))
}

func (s *Server) showCluster(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	c, err := s.kube.Cluster(r.Context(), name)
	if err != nil {
		s.fail(w, err)
		return
	}
	if c == nil {
		w.WriteHeader(http.StatusNotFound)
	}
	s.render(w, r, views.ClusterPage(name, c))
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	// Secrets have no YAML name, so they aren't in it.
	text, err := yaml.Marshal(s.config)
	if err != nil {
		s.fail(w, err)
		return
	}
	slots, err := kube.AllSlots(s.config)
	if err != nil {
		s.fail(w, err)
		return
	}
	layout, err := s.kube.IPLayout(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, r, views.SettingsPage(views.SettingsData{Config: s.config, YAML: string(text), Slots: len(slots), KubernetesVersions: s.kube.KubernetesVersions(), Layout: layout}))
}

func (s *Server) newCluster(w http.ResponseWriter, r *http.Request) {
	usage, err := s.kube.SlotUsage(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	d := s.config.Workers.Default
	values := map[string]string{
		"kubernetesVersion":    s.kube.DefaultKubernetesVersion(),
		"controlPlaneReplicas": "1",
		"workers":              "2",
		"workerCores":          strconv.Itoa(d.Cores),
		"workerMemoryGB":       strconv.Itoa(d.MemoryMiB / 1024),
		"workerDiskGB":         strconv.Itoa(d.DiskGB),
	}
	// OIDC discovery is on by default when it can be, with a DNS zone. Public
	// through NetBird stays off: it publishes the keys without login.
	if s.config.DNS.Zone != "" {
		values["oidcDiscovery"] = "on"
	}
	s.render(w, r, views.NewClusterPage(views.FormData{
		Config:   s.config,
		Usage:    usage,
		Versions: s.kube.KubernetesVersions(),
		Values:   values,
	}))
}

// workersField re-renders the workers input with the limit for the chosen
// number of control plane nodes, and lowers the value if it is above it.

func (s *Server) workersField(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cp, _ := strconv.Atoi(q.Get("controlPlaneReplicas"))
	workers, err := strconv.Atoi(q.Get("workers"))
	if limit := kube.MaxWorkers(s.config, cp); err != nil || workers > limit {
		workers = min(2, limit)
		if err == nil {
			workers = limit
		}
	}
	s.render(w, r, views.WorkersField(views.FormData{
		Config: s.config,
		Values: map[string]string{
			"controlPlaneReplicas": q.Get("controlPlaneReplicas"),
			"workers":              strconv.Itoa(workers),
		},
	}))
}

func (s *Server) createCluster(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	values := map[string]string{}
	for k := range r.PostForm {
		values[k] = r.PostForm.Get(k)
	}
	form := views.FormData{Config: s.config, Values: values, Versions: s.kube.KubernetesVersions()}
	form.Usage, _ = s.kube.SlotUsage(r.Context())

	p, errs := kube.ParseForm(s.config, form.Versions, r.PostForm.Get)
	if len(errs) > 0 {
		form.Errors = errs
		s.render(w, r, views.NewClusterForm(form))
		return
	}
	if err := s.kube.Create(r.Context(), p); err != nil {
		s.log.Error(err, "creating cluster", "name", p.Name)
		form.Error = err.Error()
		s.render(w, r, views.NewClusterForm(form))
		return
	}
	s.log.Info("created cluster", "name", p.Name)
	w.Header().Set("HX-Redirect", "/clusters/"+p.Name)
}

func (s *Server) deleteCluster(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	// The dialog only enables the button when "delete" is typed, but a
	// request without it is refused here too.
	if err := r.ParseForm(); err != nil || r.PostForm.Get("confirm") != "delete" {
		http.Error(w, `type "delete" to confirm`, http.StatusBadRequest)
		return
	}
	if err := s.kube.Delete(r.Context(), name); err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("deleting cluster", "name", name)
	w.Header().Set("HX-Redirect", "/")
}

// scaleForm is the body of the scale dialog, from the cluster's current
// state. It is loaded each time the dialog opens.
func (s *Server) scaleForm(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	c, err := s.kube.Cluster(r.Context(), name)
	if err != nil {
		s.fail(w, err)
		return
	}
	if c == nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, r, views.ScaleDialogBody(name, c))
}

// scaleWorkers sets the number of workers. A refusal is shown in the dialog;
// on success the dialog is closed.
func (s *Server) scaleWorkers(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("workers")))
	if err != nil {
		s.render(w, r, views.ScaleError("Enter a number of workers."))
		return
	}
	if err := s.kube.ScaleWorkers(r.Context(), name, n); err != nil {
		var refused *kube.ScaleError
		if !errors.As(err, &refused) {
			s.log.Error(err, "scaling workers", "cluster", name)
		}
		s.render(w, r, views.ScaleError(err.Error()))
		return
	}
	s.log.Info("scaling workers", "cluster", name, "workers", n)
	s.closeDialog(w, views.ScaleDialogID)
}

// hubbleForm is the body of the Hubble dialog, from the cluster's current state.
func (s *Server) hubbleForm(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	c, err := s.kube.Cluster(r.Context(), name)
	if err != nil {
		s.fail(w, err)
		return
	}
	if c == nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, r, views.HubbleDialogBody(name, c))
}

// setHubble turns Hubble's relay and UI on or off. A refusal is shown in the
// dialog; on success the dialog is closed.
func (s *Server) setHubble(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	on := r.FormValue("enable") == "true"
	if err := s.kube.SetHubble(r.Context(), name, on); err != nil {
		var refused *kube.ScaleError
		if !errors.As(err, &refused) {
			s.log.Error(err, "setting Hubble", "cluster", name)
		}
		s.render(w, r, views.ScaleError(err.Error()))
		return
	}
	s.log.Info("setting Hubble", "cluster", name, "on", on)
	s.closeDialog(w, views.HubbleDialogID)
}

// oidcForm is the body of the OIDC discovery dialog, from the cluster's
// current state.
func (s *Server) oidcForm(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	c, err := s.kube.Cluster(r.Context(), name)
	if err != nil {
		s.fail(w, err)
		return
	}
	if c == nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, r, views.OIDCDialogBody(name, c))
}

// setOIDC turns the OIDC discovery add-on on or off. A refusal is shown in
// the dialog; on success the dialog is closed.
func (s *Server) setOIDC(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	on := r.FormValue("enable") == "true"
	public := r.FormValue("public") != ""
	if err := s.kube.SetOIDCDiscovery(r.Context(), name, on, public); err != nil {
		var refused *kube.ScaleError
		if !errors.As(err, &refused) {
			s.log.Error(err, "setting OIDC discovery", "cluster", name)
		}
		s.render(w, r, views.ScaleError(err.Error()))
		return
	}
	s.log.Info("setting OIDC discovery", "cluster", name, "on", on, "public", public)
	s.closeDialog(w, views.OIDCDialogID)
}

// upgradeForm is the body of the upgrade dialog, from the cluster's current
// state. It is loaded each time the dialog opens.
func (s *Server) upgradeForm(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	c, err := s.kube.Cluster(r.Context(), name)
	if err != nil {
		s.fail(w, err)
		return
	}
	if c == nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, r, views.UpgradeDialogBody(name, c))
}

// upgrade starts upgrading a cluster. A refusal is shown in the dialog; on
// success the dialog is closed.
func (s *Server) upgrade(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	target := r.FormValue("version")
	if err := s.kube.StartUpgrade(r.Context(), name, target); err != nil {
		var refused *kube.ScaleError
		if !errors.As(err, &refused) {
			s.log.Error(err, "starting an upgrade", "cluster", name)
		}
		s.render(w, r, views.ScaleError(err.Error()))
		return
	}
	s.log.Info("upgrading", "cluster", name, "version", target)
	s.closeDialog(w, views.UpgradeDialogID)
}

// haForm is the body of the HA dialog, from the cluster's current state. It
// is loaded each time the dialog opens.
func (s *Server) haForm(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	c, err := s.kube.Cluster(r.Context(), name)
	if err != nil {
		s.fail(w, err)
		return
	}
	if c == nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, r, views.HADialogBody(name, c))
}

// setHA turns control plane HA on or off. A refusal is shown in the dialog;
// on success the dialog is closed.
func (s *Server) setHA(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	ha := r.FormValue("enable") == "true"
	if err := s.kube.SetControlPlaneHA(r.Context(), name, ha); err != nil {
		var refused *kube.ScaleError
		if !errors.As(err, &refused) {
			s.log.Error(err, "setting control plane HA", "cluster", name)
		}
		s.render(w, r, views.ScaleError(err.Error()))
		return
	}
	s.log.Info("setting control plane HA", "cluster", name, "ha", ha)
	s.closeDialog(w, views.HADialogID)
}

// demoForm is the body of the demo dialog, from the demo's current state. It
// is loaded each time the dialog opens.
func (s *Server) demoForm(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	c, err := s.kube.Cluster(r.Context(), name)
	if err != nil {
		s.fail(w, err)
		return
	}
	if c == nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, r, views.DemoDialogBody(name, c))
}

// deployDemo deploys or changes the whoami demo. An error is shown in the
// dialog; on success the dialog is closed.
func (s *Server) deployDemo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	o := kube.DemoOptions{
		Gateway:        r.PostForm.Get("gateway") == "on",
		DefaultGateway: r.PostForm.Get("defaultgateway") == "on",
		NetBird:        r.PostForm.Get("netbird") == "on",
		Domain:         r.PostForm.Get("domain"),
	}
	if msg := o.Validate(); msg != "" {
		s.render(w, r, views.DemoError(msg))
		return
	}
	if err := s.kube.DeployDemo(r.Context(), name, o); err != nil {
		s.log.Error(err, "deploying the demo", "cluster", name)
		s.render(w, r, views.DemoError(err.Error()))
		return
	}
	s.log.Info("deployed the demo", "cluster", name, "gateway", o.Gateway, "default-gateway", o.DefaultGateway, "netbird", o.NetBird, "domain", o.Domain)
	s.closeDialog(w, views.DemoDialogID)
}

// removeDemo removes the whoami demo. An error is shown in the dialog; on
// success the dialog is closed.
func (s *Server) removeDemo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.kube.RemoveDemo(r.Context(), name); err != nil {
		s.log.Error(err, "removing the demo", "cluster", name)
		s.render(w, r, views.DemoError(err.Error()))
		return
	}
	s.log.Info("removed the demo", "cluster", name)
	s.closeDialog(w, views.DemoRemoveDialogID)
}

// download serves a key of the <cluster>-<suffix> Secret as a file.
func (s *Server) download(suffix, key string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		data, err := s.kube.Secret(r.Context(), name+"-"+suffix, key)
		if err != nil {
			http.Error(w, "not available yet: "+err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name+"."+suffix))
		w.Write(data)
	}
}

// events is the server-sent events stream. Without a query it sends the
// "clusters" event with the table of the cluster list. With ?cluster=name it
// sends the "cluster" event with the detail of that cluster. Each event is the
// rendered HTML, which htmx swaps into the element with the matching sse-swap.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	// Stops nginx-based ingresses from buffering the stream.
	w.Header().Set("X-Accel-Buffering", "no")

	name := r.URL.Query().Get("cluster")
	// The broker publishes namespace/name keys.
	filter := ""
	if name != "" {
		filter = s.config.Namespace + "/" + name
	}

	sub := s.broker.Subscribe()
	defer s.broker.Unsubscribe(sub)

	send := func() error {
		var c templ.Component
		event := "clusters"
		if filter == "" {
			clusters, err := s.kube.Clusters(r.Context())
			if err != nil {
				return err
			}
			c = views.ClusterTable(clusters)
			usage, err := s.kube.SlotUsage(r.Context())
			if err != nil {
				return err
			}
			// The free slot count is a separate event, in the page header.
			if err := writeEvent(r.Context(), w, flusher, "slots", views.SlotCount(usage)); err != nil {
				return err
			}
		} else {
			cl, err := s.kube.Cluster(r.Context(), name)
			if err != nil {
				return err
			}
			event, c = "cluster", views.ClusterDetail(name, cl)
		}
		return writeEvent(r.Context(), w, flusher, event, c)
	}

	// The current state first, so a reconnecting tab catches up on what it missed.
	if err := send(); err != nil {
		s.logStreamError(err)
		return
	}

	keepAlive := time.NewTicker(20 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case key := <-sub:
			if filter != "" && key != filter {
				continue
			}
			// A change usually comes in bursts, e.g. a Machine and its Cluster.
			// Wait a moment and send one render for the whole burst.
			debounce(sub, filter, 250*time.Millisecond)
			if err := send(); err != nil {
				s.logStreamError(err)
				return
			}
		}
	}
}

// logStreamError logs a failed event, unless the tab just went away.
func (s *Server) logStreamError(err error) {
	if !errors.Is(err, context.Canceled) {
		s.log.Error(err, "sending event")
	}
}

// debounce drains the channel until it has been quiet for d.
func debounce(sub chan string, filter string, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case key := <-sub:
			if filter == "" || key == filter {
				t.Reset(d)
			}
		case <-t.C:
			return
		}
	}
}

func writeEvent(ctx context.Context, w http.ResponseWriter, f http.Flusher, event string, c templ.Component) error {
	var buf bytes.Buffer
	if err := c.Render(ctx, &buf); err != nil {
		return err
	}
	fmt.Fprintf(w, "event: %s\n", event)
	// Every line of the payload needs its own data: prefix.
	for _, line := range strings.Split(buf.String(), "\n") {
		fmt.Fprintf(w, "data: %s\n", line)
	}
	fmt.Fprint(w, "\n")
	f.Flush()
	return nil
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := c.Render(r.Context(), w); err != nil {
		s.log.Error(err, "rendering")
	}
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	s.log.Error(err, "request failed")
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

// closeDialog closes a dialog after its form did its work. The page updates
// by itself from the cluster's changes, so it isn't reloaded, which would
// blink. See static/console.js.
func (s *Server) closeDialog(w http.ResponseWriter, id string) {
	w.Header().Set("HX-Trigger", fmt.Sprintf(`{"forge:close-dialog":%q}`, id))
}
