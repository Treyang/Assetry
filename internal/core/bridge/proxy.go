package bridge

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	defaultScutilPath    = "/usr/sbin/scutil"
	defaultScutilTimeout = 3 * time.Second
	defaultProxyCacheTTL = 30 * time.Second
	scutilProxyArguments = "--proxy"
)

type proxyRule struct {
	host, suffix string
	cidr         *net.IPNet
}
type systemProxy struct {
	httpEnabled, httpsEnabled, socksEnabled, pacEnabled bool
	httpHost, httpsHost, socksHost                      string
	httpPort, httpsPort, socksPort                      int
	exceptions                                          []proxyRule
}

func (p systemProxy) manualProxyEnabled() bool {
	return p.httpEnabled || p.httpsEnabled || p.socksEnabled
}

func (p systemProxy) matchesException(host string) bool {
	l := strings.ToLower(strings.Trim(host, "[]"))
	ip := net.ParseIP(l)
	for _, r := range p.exceptions {
		if r.cidr != nil {
			if ip != nil && r.cidr.Contains(ip) {
				return true
			}
		} else if (r.host != "" && l == r.host) || (r.suffix != "" && (l == r.suffix || strings.HasSuffix(l, "."+r.suffix))) {
			return true
		}
	}
	return false
}

func (p systemProxy) proxyForURL(target *url.URL) *url.URL {
	host, port := "", 0
	if target.Scheme == "https" && p.httpsEnabled {
		host, port = p.httpsHost, p.httpsPort
	} else if target.Scheme == "http" && p.httpEnabled {
		host, port = p.httpHost, p.httpPort
	}
	if host != "" {
		return buildProxyURL("http", host, port)
	}
	if p.socksEnabled {
		return buildProxyURL("socks5", p.socksHost, p.socksPort)
	}
	return nil
}

func buildProxyURL(scheme, host string, port int) *url.URL {
	if host = strings.TrimSpace(host); host == "" || port < 1 || port > 65535 {
		return nil
	}
	return &url.URL{Scheme: scheme, Host: net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))}
}

func parseScutilProxy(output string) systemProxy {
	var cfg systemProxy
	inEx := false
	for _, line := range strings.Split(output, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || t == "<dictionary> {" {
			continue
		}
		if strings.Contains(t, "<array>") {
			inEx = strings.TrimSpace(strings.SplitN(t, ":", 2)[0]) == "ExceptionsList"
			continue
		}
		if t == "}" || t == "}," {
			inEx = false
			continue
		}
		k, v, ok := strings.Cut(t, " : ")
		if !ok {
			if k, v, ok = strings.Cut(t, ":"); !ok {
				continue
			}
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if inEx {
			if r, ok := parseProxyException(v); ok {
				cfg.exceptions = append(cfg.exceptions, r)
			}
			continue
		}
		switch k {
		case "HTTPEnable":
			cfg.httpEnabled = v == "1"
		case "HTTPProxy":
			cfg.httpHost = v
		case "HTTPPort":
			cfg.httpPort, _ = strconv.Atoi(v)
		case "HTTPSEnable":
			cfg.httpsEnabled = v == "1"
		case "HTTPSProxy":
			cfg.httpsHost = v
		case "HTTPSPort":
			cfg.httpsPort, _ = strconv.Atoi(v)
		case "SOCKSEnable":
			cfg.socksEnabled = v == "1"
		case "SOCKSProxy":
			cfg.socksHost = v
		case "SOCKSPort":
			cfg.socksPort, _ = strconv.Atoi(v)
		case "ProxyAutoConfigEnable":
			cfg.pacEnabled = v == "1"
		}
	}
	return cfg
}

func parseProxyException(raw string) (proxyRule, bool) {
	v := strings.TrimSpace(strings.TrimSuffix(raw, ","))
	if v == "" || strings.ContainsAny(v, "<>") {
		return proxyRule{}, false
	}
	if strings.Contains(v, "/") {
		_, netw, err := net.ParseCIDR(v)
		return proxyRule{cidr: netw}, err == nil
	}
	if sfx, ok := strings.CutPrefix(v, "*."); ok {
		sfx = strings.ToLower(sfx)
		return proxyRule{suffix: sfx}, sfx != ""
	}
	return proxyRule{host: strings.ToLower(strings.Trim(v, "[]"))}, true
}

func runScutilProxy(ctx context.Context, path string, timeout time.Duration) (string, error) {
	if path == "" {
		path = defaultScutilPath
	}
	if timeout <= 0 {
		timeout = defaultScutilTimeout
	}
	rCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(rCtx, path, scutilProxyArguments).Output()
	if err != nil {
		return "", fmt.Errorf("执行 %s --proxy 失败: %w", path, err)
	}
	return string(out), nil
}

func (f *ImageFetcher) systemProxyConfig(ctx context.Context) (systemProxy, bool) {
	f.proxyMu.Lock()
	defer f.proxyMu.Unlock()
	now := f.opts.Now()
	if !f.proxyLoadedAt.IsZero() && now.Sub(f.proxyLoadedAt) < f.opts.ProxyCacheTTL {
		return f.proxyCache, f.proxyCacheOK
	}
	f.proxyLoadedAt, f.proxyCacheOK, f.proxyCache = now, false, systemProxy{}
	if out, err := f.opts.RunScutil(ctx); err == nil {
		f.proxyCache, f.proxyCacheOK = parseScutilProxy(out), true
	}
	return f.proxyCache, f.proxyCacheOK
}

func (f *ImageFetcher) proxyForRequest(ctx context.Context, target *url.URL) (*url.URL, bool) {
	if f.envProxyOverride != nil {
		return f.envProxyOverride(target), false
	}
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			p, _ := http.ProxyFromEnvironment(&http.Request{URL: target})
			return p, false
		}
	}
	cfg, ok := f.systemProxyConfig(ctx)
	if !ok || cfg.matchesException(target.Hostname()) {
		return nil, false
	}
	if cfg.manualProxyEnabled() {
		return cfg.proxyForURL(target), false
	}
	return nil, cfg.pacEnabled
}
