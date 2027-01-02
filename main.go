package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"k8s.io/klog/v2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/kerwood/forge/internal/broker"
	"github.com/kerwood/forge/internal/config"
	"github.com/kerwood/forge/internal/dns"
	"github.com/kerwood/forge/internal/kube"
	"github.com/kerwood/forge/internal/version"
	"github.com/kerwood/forge/internal/web"
)

func main() {
	addr := flag.String("listen", ":8080", "address to listen on")
	configPath := flag.String("config", "", "path to the config file, see config.example.yaml")
	// Not 5353, which is mDNS, open on most desktops, and not 53, which needs
	// root.
	dnsListen := flag.String("dns-listen", ":8053", "address the DNS server listens on, UDP and TCP")
	opts := zap.Options{}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	log := zap.New(zap.UseFlagOptions(&opts))
	ctrl.SetLogger(log)
	// client-go logs through klog, e.g. failed watches on workload clusters.
	klog.SetLogger(log.WithName("client-go"))

	if err := run(*addr, *configPath, *dnsListen); err != nil {
		log.Error(err, "exiting")
		os.Exit(1)
	}
}

func run(addr, configPath, dnsListen string) error {
	log := ctrl.Log.WithName("forge")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("starting Forge", "version", version.String())

	cfg, err := config.Load(configPath)
	if err != nil {
		// As plain text, since the log would put the list of problems on one line.
		fmt.Fprintln(os.Stderr, err)
		return errors.New("the config isn't valid")
	}
	if err := cfg.ResolveCCMManifest(ctx, http.DefaultClient); err != nil {
		return err
	}
	log.Info("Talos cloud controller manager", "manifest", cfg.Talos.CCMManifest)
	// In-cluster config when running as a pod, otherwise $KUBECONFIG or ~/.kube/config.
	restCfg, err := ctrl.GetConfig()
	if err != nil {
		return err
	}

	b := broker.New()
	k, err := kube.New(restCfg, cfg, b, log.WithName("kube"))
	if err != nil {
		return err
	}
	log.Info("starting watches")
	if err := k.Start(ctx); err != nil {
		return err
	}

	// DNS for the zone, see internal/dns. The console keeps running if it
	// can't listen, e.g. when the port is taken.
	if cfg.DNSServer() {
		d := dns.New(cfg.DNS.Zone, k.GatewayIP, log.WithName("dns"))
		go func() {
			if err := d.Run(ctx, dnsListen); err != nil {
				log.Error(err, "the DNS server stopped, names in the zone don't resolve", "zone", cfg.DNS.Zone, "address", dnsListen)
			}
		}()
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           web.New(k, b, cfg, log.WithName("web")).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// No WriteTimeout, since the event streams stay open.
		// Request contexts end on shutdown, which closes the event streams.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Error(err, "shutting down the web server")
		}
	}()
	log.Info("listening", "addr", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
