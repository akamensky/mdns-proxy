package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"mdns-proxy/config"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

var (
	proxies atomic.Pointer[map[string]*httputil.ReverseProxy]

	// Port which HTTPS is served on, 0 if it is not
	httpsPort atomic.Int32
)

func init() {
	proxies.Store(&map[string]*httputil.ReverseProxy{})

	go func() {
		signalChan := make(chan os.Signal, 1)
		signal.Notify(signalChan, os.Interrupt, syscall.SIGTERM)

		srv := &http.Server{
			Addr:    config.ListenAddr,
			Handler: http.HandlerFunc(handle),
		}

		go func() {
			<-signalChan
			slog.Info("Received signal, shutting down server...")
			if err := srv.Shutdown(context.Background()); err != nil {
				slog.Error("Error during server shutdown", slog.String("error", err.Error()))
			}
		}()

		if err := srv.ListenAndServe(); err != nil {
			if errors.Is(err, http.ErrServerClosed) {
				os.Exit(0)
			} else {
				slog.Error("Server error", slog.String("error", err.Error()))
				os.Exit(1)
			}
		}
	}()
}

func handle(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	proxy, ok := (*proxies.Load())[strings.ToLower(host)]
	if !ok {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}

	proto := "https"
	if r.TLS == nil {
		proto = "http"
		// Only names of the regular domain are in the certificate
		if port := httpsPort.Load(); port != 0 && strings.HasSuffix(strings.ToLower(host), "."+config.DNSSuffix) {
			if port != 443 {
				host = net.JoinHostPort(host, strconv.Itoa(int(port)))
			}
			// Temporary, so that browsers do not remember it if HTTPS gets disabled
			http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusTemporaryRedirect)
			return
		}
	}

	r.Header.Set("X-Forwarded-Host", r.Host)
	r.Header.Set("X-Forwarded-Proto", proto)
	if ip, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		r.Header.Set("X-Real-IP", ip)
	}

	proxy.ServeHTTP(w, r)
}

// ServeTLS serves the same as the HTTP server over HTTPS, and has that redirect
// names of the regular domain. If the address cannot be used, HTTP goes on as
// before and the address is tried again later.
func ServeTLS(listenAddr string, getCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error)) {
	var lastError string
	for ; ; time.Sleep(5 * time.Second) {
		listener, err := net.Listen("tcp", listenAddr)
		if err == nil {
			lastError = ""
			slog.Info(fmt.Sprintf("Serving HTTPS on %s", listenAddr))
			httpsPort.Store(int32(listener.Addr().(*net.TCPAddr).Port))
			srv := &http.Server{
				Handler:   http.HandlerFunc(handle),
				TLSConfig: &tls.Config{GetCertificate: getCertificate},
				ErrorLog:  log.New(io.Discard, "", 0), // clients aborting handshakes
			}
			err = srv.ServeTLS(listener, "", "")
			httpsPort.Store(0)
		}
		if err.Error() != lastError {
			lastError = err.Error()
			slog.Error("Failed to serve HTTPS, will keep trying", slog.String("error", lastError))
		}
	}
}

func SetRules(rules map[string]string) error {
	var wrappedError error

	newProxies := make(map[string]*httputil.ReverseProxy)

	for host, addr := range rules {
		parsedURL, err := url.Parse(addr)
		if err != nil {
			if wrappedError == nil {
				wrappedError = fmt.Errorf("failed to parse URL %s: %w", addr, err)
			} else {
				wrappedError = fmt.Errorf("%w; failed to parse URL %s: %w", wrappedError, addr, err)
			}
			continue
		}
		newProxies[host] = httputil.NewSingleHostReverseProxy(parsedURL)
		newProxies[host].ErrorLog = log.New(io.Discard, "", 0)
		newProxies[host].ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {}
		newProxies[host].Transport = &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true,
			},
		}
	}

	proxies.Store(&newProxies)

	return wrappedError
}
