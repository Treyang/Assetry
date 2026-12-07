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
	lowered := strings.ToLower(strings.Trim(host, "[]"))
	ip := net.ParseIP(lowered)
	for _, rule := range p.exceptions {
		if rule.cidr != nil {
			if ip != nil && rule.cidr.Contains(ip) {
				return true
			}
		} else if (rule.host != "" && lowered == rule.host) ||
			(rule.suffix != "" && (lowered == rule.suffix || strings.HasSuffix(lowered, "."+rule.suffix))) {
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
	host = strings.TrimSpace(host)
	if host == "" || port < 1 || port > 65535 {
		return nil
	}
	return &url.URL{Scheme: scheme, Host: net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))}
}

func parseScutilProxy(output string) systemProxy {
	var cfg systemProxy
	inExceptions := false
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == "<dictionary> {" {
			continue
		}
		if strings.Contains(trimmed, "<array>") {
			inExceptions = strings.TrimSpace(strings.SplitN(trimmed, ":", 2)[0]) == "ExceptionsList"
			continue
		}
		if trimmed == "}" || trimmed == "}," {
			inExceptions = false
			continue
		}
		key, val, ok := splitScutilPair(trimmed)
		if !ok {
			continue
		}
		if inExceptions {
			if rule, ok := parseProxyException(val); ok {
				cfg.exceptions = append(cfg.exceptions, rule)
			}
			continue
		}
		switch key {
		case "HTTPEnable":
			cfg.httpEnabled = val == "1"
		case "HTTPProxy":
			cfg.httpHost = val
		case "HTTPPort":
			cfg.httpPort, _ = strconv.Atoi(val)
		case "HTTPSEnable":
			cfg.httpsEnabled = val == "1"
		case "HTTPSProxy":
			cfg.httpsHost = val
		case "HTTPSPort":
			cfg.httpsPort, _ = strconv.Atoi(val)
		case "SOCKSEnable":
			cfg.socksEnabled = val == "1"
		case "SOCKSProxy":
			cfg.socksHost = val
		case "SOCKSPort":
			cfg.socksPort, _ = strconv.Atoi(val)
		case "ProxyAutoConfigEnable":
			cfg.pacEnabled = val == "1"
		}
	}
	return cfg
}

func splitScutilPair(line string) (string, string, bool) {
	if idx := strings.Index(line, " : "); idx >= 0 {
		return strings.TrimSpace(line[:idx]), strings.TrimSpace(line[idx+3:]), true
	}
	if idx := strings.Index(line, ":"); idx >= 0 {
		return strings.TrimSpace(line[:idx]), strings.TrimSpace(line[idx+1:]), true
	}
	return "", "", false
}

func parseProxyException(raw string) (proxyRule, bool) {
	value := strings.TrimSpace(strings.TrimSuffix(raw, ","))
	if value == "" || strings.ContainsAny(value, "<>") {
		return proxyRule{}, false
	}
	if strings.Contains(value, "/") {
		_, network, err := net.ParseCIDR(value)
		return proxyRule{cidr: network}, err == nil
	}
	if strings.HasPrefix(value, "*.") {
		suffix := strings.ToLower(strings.TrimPrefix(value, "*."))
		return proxyRule{suffix: suffix}, suffix != ""
	}
	return proxyRule{host: strings.ToLower(strings.Trim(value, "[]"))}, true
}

func runScutilProxy(ctx context.Context, path string, timeout time.Duration) (string, error) {
	if path == "" {
		path = defaultScutilPath
	}
	if timeout <= 0 {
		timeout = defaultScutilTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	output, err := exec.CommandContext(runCtx, path, scutilProxyArguments).Output()
	if err != nil {
		return "", fmt.Errorf("执行 %s --proxy 失败: %w", path, err)
	}
	return string(output), nil
}

func (f *ImageFetcher) systemProxyConfig(ctx context.Context) (systemProxy, bool) {
	f.proxyMu.Lock()
	defer f.proxyMu.Unlock()
	now := f.opts.Now()
	if !f.proxyLoadedAt.IsZero() && now.Sub(f.proxyLoadedAt) < f.opts.ProxyCacheTTL {
		return f.proxyCache, f.proxyCacheOK
	}
	f.proxyLoadedAt, f.proxyCacheOK, f.proxyCache = now, false, systemProxy{}
	if output, err := f.opts.RunScutil(ctx); err == nil {
		f.proxyCache, f.proxyCacheOK = parseScutilProxy(output), true
	}
	return f.proxyCache, f.proxyCacheOK
}

func (f *ImageFetcher) envProxyFor(target *url.URL) (*url.URL, bool) {
	if f.envProxyOverride != nil {
		return f.envProxyOverride(target), true
	}
	if !envProxyConfigured() {
		return nil, false
	}
	proxy, err := http.ProxyFromEnvironment(&http.Request{URL: target})
	if err != nil {
		return nil, true
	}
	return proxy, true
}

func (f *ImageFetcher) proxyForRequest(ctx context.Context, target *url.URL) (*url.URL, bool) {
	if proxy, configured := f.envProxyFor(target); configured {
		return proxy, false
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

func envProxyConfigured() bool {
	for _, key := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}
