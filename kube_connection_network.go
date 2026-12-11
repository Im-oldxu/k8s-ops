package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const defaultClusterCIDRs = "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7"

var (
	errClusterOrigin  = errors.New("API 地址须为仅含主机和可选端口的 HTTPS 地址")
	errClusterNetwork = errors.New("目标地址不在允许的 Kubernetes 管理网段内")
	errClusterResolve = errors.New("无法解析 Kubernetes API 主机")
	dnsClusterLabel   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	numericHostLabel  = regexp.MustCompile(`^([0-9]+|0x[0-9a-f]+)$`)
)

// 这些地址即使落入显式配置的网段，也不能作为管理端点。
var specialClusterNetworks = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/32"),     // Teredo
	netip.MustParsePrefix("2001:db8::/32"), // 文档地址
	netip.MustParsePrefix("2002::/16"),     // 6to4
	netip.MustParsePrefix("3fff::/20"),     // 文档地址
	netip.MustParsePrefix("fd00:ec2::/64"), // 云实例本地服务
	netip.MustParsePrefix("100.100.100.200/32"),
	netip.MustParsePrefix("168.63.129.16/32"),
}

type clusterNetwork struct {
	ranges []netip.Prefix
	lookup func(context.Context, string, string) ([]netip.Addr, error)
}

func parseClusterNetwork(cidrs string) (clusterNetwork, error) {
	if strings.TrimSpace(cidrs) == "" {
		cidrs = defaultClusterCIDRs
	}
	n := clusterNetwork{lookup: net.DefaultResolver.LookupNetIP}
	for s := range strings.SplitSeq(cidrs, ",") {
		p, err := netip.ParsePrefix(strings.TrimSpace(s))
		if err != nil || p.Addr().Is4In6() {
			return clusterNetwork{}, errors.New("管理网段须为逗号分隔的 IPv4 或 IPv6 CIDR")
		}
		n.ranges = append(n.ranges, p.Masked())
	}
	return n, nil
}

func usableClusterIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if ip.IsLoopback() {
		return true
	}
	if !ip.IsGlobalUnicast() {
		return false
	}
	// IPv6 仅接受普通全局单播及 ULA，排除地址转换、废弃站点本地等前缀。
	if ip.Is6() && !ip.IsPrivate() && ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, p := range specialClusterNetworks {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func (n clusterNetwork) allows(ip netip.Addr) bool {
	if !usableClusterIP(ip) {
		return false
	}
	ip = ip.Unmap()
	for _, p := range n.ranges {
		// 只有专门写入的回环前缀可以开启本机连接。
		if p.Contains(ip) && (!ip.IsLoopback() || p.Addr().IsLoopback()) {
			return true
		}
	}
	return false
}

// normalizeClusterEndpoint 只处理可保存的 origin。错误不包含输入，也不触发 DNS。
func normalizeClusterEndpoint(endpoint string) (string, error) {
	if len(endpoint) > 2048 || strings.IndexFunc(endpoint, func(r rune) bool { return r < 0x20 || r > 0x7e }) >= 0 {
		return "", errClusterOrigin
	}
	endpoint = strings.Trim(endpoint, " ")
	if strings.ContainsAny(endpoint, "?#%@\\ ") {
		return "", errClusterOrigin
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || strings.HasSuffix(u.Host, ":") {
		return "", errClusterOrigin
	}
	bracketed := strings.HasPrefix(u.Host, "[")
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	ip, err := netip.ParseAddr(host)
	if err == nil {
		if bracketed != ip.Is6() || !usableClusterIP(ip) {
			return "", errClusterOrigin
		}
		ip = ip.Unmap()
		host = ip.String()
	} else {
		if bracketed || len(host) > 253 {
			return "", errClusterOrigin
		}
		// 某些系统解析器会把十进制整数、八进制或缩写 IPv4 当成地址。
		allNumeric := true
		for label := range strings.SplitSeq(host, ".") {
			if !dnsClusterLabel.MatchString(label) {
				return "", errClusterOrigin
			}
			allNumeric = allNumeric && numericHostLabel.MatchString(label)
		}
		if allNumeric {
			return "", errClusterOrigin
		}
	}
	port := u.Port()
	if port != "" {
		p, err := strconv.ParseUint(port, 10, 16)
		if err != nil || p == 0 {
			return "", errClusterOrigin
		}
		if p != 443 {
			return "https://" + net.JoinHostPort(host, strconv.FormatUint(p, 10)), nil
		}
	}
	if ip.Is6() {
		host = "[" + host + "]"
	}
	return "https://" + host, nil
}

func (n clusterNetwork) dial(ctx context.Context, host, port string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var addresses []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		addresses = []netip.Addr{ip}
	} else {
		if n.lookup == nil {
			return nil, errClusterResolve
		}
		addresses, err = n.lookup(ctx, "ip", host)
		if err != nil || len(addresses) == 0 {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errClusterResolve
		}
	}
	// 每次新建连接都检查全部 DNS 结果。最终只拨号已核验的数字地址，
	// 同一主机的 A/AAAA 回退不重新解析域名，也不遍历管理网段。
	for _, ip := range addresses {
		if !n.allows(ip) {
			return nil, errClusterNetwork
		}
	}
	var tried4, tried6 bool
	var lastErr error
	for _, ip := range addresses {
		ip = ip.Unmap()
		if ip.Is4() && tried4 || ip.Is6() && tried6 {
			continue
		}
		if ip.Is4() {
			tried4 = true
		} else {
			tried6 = true
		}
		dialer := net.Dialer{Timeout: 1500 * time.Millisecond}
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}
