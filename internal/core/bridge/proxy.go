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

// 系统代理读取的默认参数（macOS：从 Finder/Dock 启动的进程读不到系统代理，必须问 scutil）。
const (
	defaultScutilPath     = "/usr/sbin/scutil"
	defaultScutilTimeout  = 3 * time.Second
	defaultProxyCacheTTL  = 30 * time.Second
	scutilProxyArguments  = "--proxy"
	envProxyLowercaseHTTP = "http_proxy"
)

// proxyRule 是系统代理 ExceptionsList 里的一条规则。
type proxyRule struct {
	// host 为「完全相同」规则（大小写不敏感）。
	host string
	// suffix 为 *.suffix 规则时记录的域名后缀。
	suffix string
	// cidr 为 CIDR 规则，只对 IP 字面量主机生效。
	cidr *net.IPNet
}

// systemProxy 是 scutil --proxy 解析后的结构化结果。
type systemProxy struct {
	httpEnabled  bool
	httpHost     string
	httpPort     int
	httpsEnabled bool
	httpsHost    string
	httpsPort    int
	socksEnabled bool
	socksHost    string
	socksPort    int
	pacEnabled   bool
	exceptions   []proxyRule
}

// manualProxyEnabled 判断是否开启了任一手动代理。
func (p systemProxy) manualProxyEnabled() bool {
	return p.httpEnabled || p.httpsEnabled || p.socksEnabled
}

// matchesException 判断目标主机是否命中不走代理的例外列表。
func (p systemProxy) matchesException(host string) bool {
	lowered := strings.ToLower(strings.Trim(host, "[]"))
	ip := net.ParseIP(lowered)
	for _, rule := range p.exceptions {
		if rule.cidr != nil {
			// CIDR 例外只对 IP 字面量主机生效
			if ip != nil && rule.cidr.Contains(ip) {
				return true
			}
			continue
		}
		if rule.host != "" && lowered == rule.host {
			return true
		}
		if rule.suffix != "" {
			if lowered == rule.suffix || strings.HasSuffix(lowered, "."+rule.suffix) {
				return true
			}
		}
	}
	return false
}

// proxyForURL 按目标协议选代理：https 目标用 HTTPS 代理，http 目标用 HTTP 代理，对应项没开再用 SOCKS。
func (p systemProxy) proxyForURL(target *url.URL) *url.URL {
	var host string
	var port int
	switch target.Scheme {
	case "https":
		if p.httpsEnabled {
			host, port = p.httpsHost, p.httpsPort
		}
	case "http":
		if p.httpEnabled {
			host, port = p.httpHost, p.httpPort
		}
	}
	if host == "" {
		if p.socksEnabled {
			return buildProxyURL("socks5", p.socksHost, p.socksPort)
		}
		return nil
	}
	return buildProxyURL("http", host, port)
}

// buildProxyURL 组装代理地址；主机或端口非法时返回 nil（按未配置处理）。
func buildProxyURL(scheme, host string, port int) *url.URL {
	host = strings.TrimSpace(host)
	if host == "" || port < 1 || port > 65535 {
		return nil
	}
	return &url.URL{Scheme: scheme, Host: net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))}
}

// parseScutilProxy 解析 scutil --proxy 的字典输出（纯函数，便于用本机真实输出做夹具测试）。
func parseScutilProxy(output string) systemProxy {
	var config systemProxy
	inExceptions := false
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, "<array>") {
			key := strings.TrimSpace(strings.SplitN(trimmed, ":", 2)[0])
			inExceptions = key == "ExceptionsList"
			continue
		}
		if trimmed == "}" || trimmed == "}," {
			inExceptions = false
			continue
		}
		if trimmed == "<dictionary> {" {
			continue
		}
		key, value, ok := splitScutilPair(trimmed)
		if !ok {
			continue
		}
		if inExceptions {
			if rule, ok := parseProxyException(value); ok {
				config.exceptions = append(config.exceptions, rule)
			}
			continue
		}
		switch key {
		case "HTTPEnable":
			config.httpEnabled = value == "1"
		case "HTTPProxy":
			config.httpHost = value
		case "HTTPPort":
			config.httpPort, _ = strconv.Atoi(value)
		case "HTTPSEnable":
			config.httpsEnabled = value == "1"
		case "HTTPSProxy":
			config.httpsHost = value
		case "HTTPSPort":
			config.httpsPort, _ = strconv.Atoi(value)
		case "SOCKSEnable":
			config.socksEnabled = value == "1"
		case "SOCKSProxy":
			config.socksHost = value
		case "SOCKSPort":
			config.socksPort, _ = strconv.Atoi(value)
		case "ProxyAutoConfigEnable":
			config.pacEnabled = value == "1"
		}
	}
	return config
}

// splitScutilPair 拆分 scutil 字典里的一行 "key : value"；优先按 " : " 切分，
// 这样值里带冒号的 IPv6 地址（如 2001:db8::1）不会被截断。
func splitScutilPair(line string) (key, value string, ok bool) {
	if idx := strings.Index(line, " : "); idx >= 0 {
		return strings.TrimSpace(line[:idx]), strings.TrimSpace(line[idx+3:]), true
	}
	idx := strings.Index(line, ":")
	if idx < 0 {
		return "", "", false
	}
	return strings.TrimSpace(line[:idx]), strings.TrimSpace(line[idx+1:]), true
}

// parseProxyException 把一条例外规则转换成匹配结构；<local> 等不支持的写法直接忽略。
func parseProxyException(raw string) (proxyRule, bool) {
	value := strings.TrimSpace(strings.TrimSuffix(raw, ","))
	if value == "" || strings.ContainsAny(value, "<>") {
		return proxyRule{}, false
	}
	if strings.Contains(value, "/") {
		_, network, err := net.ParseCIDR(value)
		if err != nil {
			return proxyRule{}, false
		}
		return proxyRule{cidr: network}, true
	}
	if strings.HasPrefix(value, "*.") {
		suffix := strings.ToLower(strings.TrimPrefix(value, "*."))
		if suffix == "" {
			return proxyRule{}, false
		}
		return proxyRule{suffix: suffix}, true
	}
	return proxyRule{host: strings.ToLower(strings.Trim(value, "[]"))}, true
}

// runScutilProxy 执行 /usr/sbin/scutil --proxy（绝对路径、固定参数、不经 shell）并返回原始输出。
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

// systemProxyConfig 返回系统代理配置（缓存 30 秒）；scutil 不可用或执行失败时返回 false（直连）。
func (f *ImageFetcher) systemProxyConfig(ctx context.Context) (systemProxy, bool) {
	f.proxyMu.Lock()
	defer f.proxyMu.Unlock()
	now := f.opts.Now()
	if !f.proxyLoadedAt.IsZero() && now.Sub(f.proxyLoadedAt) < f.opts.ProxyCacheTTL {
		return f.proxyCache, f.proxyCacheOK
	}
	f.proxyLoadedAt = now
	f.proxyCacheOK = false
	f.proxyCache = systemProxy{}
	output, err := f.opts.RunScutil(ctx)
	if err != nil {
		return f.proxyCache, false
	}
	f.proxyCache = parseScutilProxy(output)
	f.proxyCacheOK = true
	return f.proxyCache, true
}

// envProxyFor 返回环境变量给出的代理决定；第二个返回值表示环境变量是否配置过代理。
// 测试可注入 envProxyOverride，避免 http.ProxyFromEnvironment 的进程级缓存影响用例。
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

// proxyForRequest 决定一次请求是否走代理：环境变量优先，其次系统代理；返回 (代理地址, 是否 PAC 直连)。
func (f *ImageFetcher) proxyForRequest(ctx context.Context, target *url.URL) (*url.URL, bool) {
	if proxy, configured := f.envProxyFor(target); configured {
		return proxy, false
	}
	config, ok := f.systemProxyConfig(ctx)
	if !ok {
		return nil, false
	}
	if config.matchesException(target.Hostname()) {
		return nil, false
	}
	if config.manualProxyEnabled() {
		return config.proxyForURL(target), false
	}
	if config.pacEnabled {
		return nil, true
	}
	return nil, false
}

// envProxyConfigured 判断环境变量里是否配置过任何代理（配置过就以环境变量为准，含 NO_PROXY 决定的直连）。
func envProxyConfigured() bool {
	for _, key := range []string{"HTTP_PROXY", envProxyLowercaseHTTP, "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}
