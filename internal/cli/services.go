package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

const servicesUsage = "shipelle: usage: shipelle services list | describe <service>[/<dataset>]  [--env NAME] [--json]"

func splitServiceRef(ref string) (string, string, error) {
	service, dataset, _ := strings.Cut(ref, "/")
	if err := secretname.CheckApp(service); err != nil {
		return "", "", fmt.Errorf("a service is an app name: %w", err)
	}
	if dataset != "" {
		if err := checkDataSet(dataset); err != nil {
			return "", "", err
		}
	}
	return service, dataset, nil
}

func serviceFail(stderr io.Writer, verb, label string, err error) int {
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s does not serve %s yet: it needs a newer shipelle server release\n", label, verb)
		return 1
	}
	fmt.Fprintf(stderr, "shipelle: %s: %v\n", verb, err)
	return 1
}

func servicesCmd(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, servicesUsage)
		return 2
	}
	switch args[0] {
	case "list":
		return servicesList(d, args[1:], stdout, stderr)
	case "describe":
		return servicesDescribe(d, args[1:], stdout, stderr)
	}
	fmt.Fprintln(stderr, servicesUsage)
	return 2
}

func servicesList(d deps, args []string, stdout, stderr io.Writer) int {
	fs, envName, asJSON, err := readFlags("services list", args, nil)
	if err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle services list [--env NAME] [--json]")
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	list, err := c.Services(ctx)
	if err != nil {
		return serviceFail(stderr, "services list", label, err)
	}
	if *asJSON {
		printJSON(stdout, list)
		return 0
	}
	if len(list.Services) == 0 {
		fmt.Fprintf(stdout, "no service is published in env %s yet\n", label)
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVICE\tURL\tVARS\tDATA SETS\tROUTES")
	for _, s := range list.Services {
		routes := fmt.Sprint(len(s.Routes))
		if s.Error != "" {
			routes = "unreadable: " + s.Error
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.Name, orDash(s.URL), orDash(strings.Join(s.Vars, ",")), orDash(strings.Join(s.Datasets, ",")), routes)
	}
	_ = tw.Flush()
	fmt.Fprintln(stdout, "next: shipelle services describe <service>[/<dataset>], shipelle attach <service>[/<dataset>] -a <app>, and shipelle proxy <service> --as <app> to call it from your machine")
	return 0
}

func servicesDescribe(d deps, args []string, stdout, stderr io.Writer) int {
	fs, envName, asJSON, err := readFlags("services describe", args, nil)
	if err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle services describe <service>[/<dataset>] [--env NAME] [--json]")
		return 2
	}
	service, dataset, err := splitServiceRef(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if dataset != "" {
		page, err := c.ServiceDataset(ctx, service, dataset)
		if err != nil {
			return serviceFail(stderr, "services describe", label, err)
		}
		if *asJSON {
			printJSON(stdout, page)
			return 0
		}
		writeMarkdown(stdout, page.Markdown)
		return 0
	}
	page, err := c.Service(ctx, service)
	if err != nil {
		return serviceFail(stderr, "services describe", label, err)
	}
	if *asJSON {
		printJSON(stdout, page)
		return 0
	}
	s := page.Service
	fmt.Fprintf(stdout, "service   %s (env %s)\nurl       %s (internal: reached by shipelle apps, or by shipelle proxy from your machine)\naudience  %s (the app asks its managed identity for a token for it)\nvars      %s (set on an app by shipelle attach)\n", s.Name, label, s.URL, s.Audience, strings.Join(s.Vars, ", "))
	if len(s.Datasets) > 0 {
		fmt.Fprintf(stdout, "data sets %s (shipelle services describe %s/<dataset>)\n", strings.Join(s.Datasets, ", "), s.Name)
	}
	fmt.Fprintln(stdout)
	writeMarkdown(stdout, s.Markdown)
	return 0
}

func writeMarkdown(w io.Writer, md string) {
	_, _ = io.WriteString(w, md)
	if !strings.HasSuffix(md, "\n") {
		fmt.Fprintln(w)
	}
}

func attachCmd(verb string) func(d deps, args []string, stdout, stderr io.Writer) int {
	return func(d deps, args []string, stdout, stderr io.Writer) int {
		return serviceAttach(d, verb, args, stdout, stderr)
	}
}

func serviceAttach(d deps, verb string, args []string, stdout, stderr io.Writer) int {
	var app, role string
	fs, envName, asJSON, err := readFlags(verb, args, func(fs *flag.FlagSet) {
		fs.StringVar(&app, "a", "", "the app")
		fs.StringVar(&app, "app", "", "the app")
		if verb == "attach" {
			fs.StringVar(&role, "role", "reader", "the app's role: reader (the only role)")
		}
	})
	usage := "shipelle: usage: shipelle detach <service>[/<dataset>] -a <app> [--env NAME] [--json]"
	if verb == "attach" {
		usage = "shipelle: usage: shipelle attach <service>[/<dataset>] -a <app> [--role reader] [--env NAME] [--json]"
	}
	if err != nil || fs.NArg() != 1 || app == "" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	service, dataset, err := splitServiceRef(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	if verb == "attach" && role != "reader" {
		fmt.Fprintln(stderr, "shipelle: --role must be reader, the only role")
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var res client.DatabaseResult
	if verb == "attach" {
		res, err = c.AttachService(ctx, service, dataset, app, role)
	} else {
		res, err = c.DetachService(ctx, service, dataset, app)
	}
	if err != nil {
		return serviceFail(stderr, verb, label, err)
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	ref := fs.Arg(0)
	vars := []string{}
	if list, ok := res["vars"].([]any); ok {
		for _, v := range list {
			vars = append(vars, fmt.Sprint(v))
		}
	}
	if verb == "attach" {
		if attached, _ := res["attached"].(bool); !attached {
			fmt.Fprintf(stdout, "app %s is already attached to %s in env %s as %v; nothing changed\n", app, ref, label, res["role"])
			return 0
		}
		fmt.Fprintf(stdout, "attached %s to app %s in env %s as %v; the app calls it with its own managed identity (no key)\n", ref, app, label, res["role"])
		fmt.Fprintf(stdout, "set %s; new revision %v\n", strings.Join(vars, ", "), res["revision"])
		fmt.Fprintf(stdout, "next: shipelle proxy %s --as %s, to call it from your machine as the app\n", service, app)
		return 0
	}
	if len(vars) > 0 {
		fmt.Fprintf(stdout, "detached %s from app %s in env %s; %s stay for its other attachments, new revision %v\n", ref, app, label, strings.Join(vars, ", "), res["revision"])
		return 0
	}
	fmt.Fprintf(stdout, "detached %s from app %s in env %s; its variables for %s are removed in new revision %v\n", ref, app, label, service, res["revision"])
	return 0
}

const proxyUsage = "shipelle: usage: shipelle proxy <service> --as <app> [--port 8765] [--env NAME]"

func proxyCmd(d deps, args []string, stdout, stderr io.Writer) int {
	var as string
	var port int
	fs, envName, _, err := readFlags("proxy", args, func(fs *flag.FlagSet) {
		fs.StringVar(&as, "as", "", "the app the calls are made as; you must be able to deploy it")
		fs.IntVar(&port, "port", 8765, "the local port, on 127.0.0.1 only")
	})
	if err != nil || fs.NArg() != 1 || as == "" || port < 0 || port > 65535 {
		fmt.Fprintln(stderr, proxyUsage)
		return 2
	}
	service := fs.Arg(0)
	for _, n := range []string{service, as} {
		if err := secretname.CheckApp(n); err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 2
		}
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	page, err := c.Service(ctx, service)
	if err != nil {
		return serviceFail(stderr, "proxy", label, err)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: proxy: %v\n", err)
		return 1
	}
	return serveProxy(ctx, ln, c, page.Service, as, label, stdout, stderr)
}

func serveProxy(ctx context.Context, ln net.Listener, c client.Client, svc client.Service, app, label string, stdout, stderr io.Writer) int {
	local := "http://" + ln.Addr().String()
	fmt.Fprintf(stdout, "shipelle proxy: %s -> %s in env %s, as app %s; every call is made with your sign-in and logged with you and the app\n", local, svc.Name, label, app)
	if len(svc.Vars) > 0 {
		fmt.Fprintf(stdout, "run your app with %s=%s; it needs no token locally (an Authorization header it sends is dropped)\n", svc.Vars[0], local)
	}
	fmt.Fprintln(stdout, "Ctrl-C stops the proxy")
	srv := &http.Server{Handler: proxyHandler(c, svc.Name, app, stderr), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(stderr, "shipelle: proxy: %v\n", err)
		return 1
	}
	return 0
}

func proxyHandler(c client.Client, service, app string, log io.Writer) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pq := r.URL.EscapedPath()
		if r.URL.RawQuery != "" {
			pq += "?" + r.URL.RawQuery
		}
		resp, err := c.Proxy(r.Context(), service, app, r.Method, pq, r.Header, r.Body)
		if err != nil {
			fmt.Fprintf(log, "shipelle proxy: %s %s: %v\n", r.Method, r.URL.Path, err)
			http.Error(w, "shipelle proxy: "+err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		fmt.Fprintf(log, "shipelle proxy: %s %s -> %d\n", r.Method, r.URL.Path, resp.StatusCode)
	})
}
