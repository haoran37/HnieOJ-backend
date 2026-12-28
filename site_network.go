package main

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
)

type siteNetwork struct {
	intranet []netip.Prefix
	proxies  []netip.Prefix
}

func readSiteNetwork() (siteNetwork, error) {
	intranet, err := parseNetworkEnv("OJ_INTRANET_CIDRS")
	if err != nil {
		return siteNetwork{}, err
	}
	proxies, err := parseNetworkEnv("OJ_TRUSTED_PROXY_CIDRS")
	if err != nil {
		return siteNetwork{}, err
	}
	return siteNetwork{intranet: intranet, proxies: proxies}, nil
}

func parseNetworkEnv(key string) ([]netip.Prefix, error) {
	configured := strings.TrimSpace(os.Getenv(key))
	if configured == "" {
		return nil, nil
	}
	var ranges []netip.Prefix
	for _, value := range strings.Split(configured, ",") {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(value))
		if err != nil || prefix.Bits() == 0 || prefix.Addr().Is4In6() {
			return nil, fmt.Errorf("%s: invalid network prefix", key)
		}
		ranges = append(ranges, prefix.Masked())
	}
	return ranges, nil
}

func prefixContains(prefixes []netip.Prefix, addr netip.Addr) bool {
	return slices.ContainsFunc(prefixes, func(prefix netip.Prefix) bool { return prefix.Contains(addr) })
}

func (n siteNetwork) client(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}
	}
	ip = ip.Unmap()
	if !prefixContains(n.proxies, ip) {
		return ip
	}

	// 只读取受信代理链，从距应用最近的一跳开始校验。
	forwarded := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	if len(forwarded) == 0 || len(forwarded) > 2048 {
		return netip.Addr{}
	}
	chain := strings.Split(forwarded, ",")
	for i := len(chain) - 1; i >= 0; i-- {
		next, err := netip.ParseAddr(strings.TrimSpace(chain[i]))
		if err != nil || next.Zone() != "" {
			return netip.Addr{}
		}
		next = next.Unmap()
		if !prefixContains(n.proxies, next) {
			return next
		}
	}
	return netip.Addr{}
}

func (n siteNetwork) allows(r *http.Request) bool {
	return prefixContains(n.intranet, n.client(r))
}

func clientAddr(q *request) netip.Addr {
	return q.network.client(q.Request)
}

func parseIPRule(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", bad("IP 规则不能为空")
	}
	if strings.Contains(s, "/") {
		prefix, err := netip.ParsePrefix(s)
		if err != nil || prefix.Bits() == 0 || prefix.Addr().Zone() != "" || prefix.Addr().Is4In6() {
			return "", bad("IP 或网段格式无效：" + s)
		}
		return prefix.Masked().String(), nil
	}
	if strings.Contains(s, "-") {
		startStr, endStr, ok := strings.Cut(s, "-")
		if !ok || strings.Contains(endStr, "-") {
			return "", bad("IP 区间格式无效：" + s)
		}
		start, err1 := netip.ParseAddr(strings.TrimSpace(startStr))
		end, err2 := netip.ParseAddr(strings.TrimSpace(endStr))
		if err1 != nil || err2 != nil || start.Zone() != "" || end.Zone() != "" {
			return "", bad("IP 区间格式无效：" + s)
		}
		start, end = start.Unmap(), end.Unmap()
		if !start.Is4() || !end.Is4() || start.Compare(end) > 0 {
			return "", bad("IPv4 区间起始地址不能大于结束地址：" + s)
		}
		return start.String() + "-" + end.String(), nil
	}
	ip, err := netip.ParseAddr(s)
	if err != nil || ip.Zone() != "" {
		return "", bad("IP 或网段格式无效：" + s)
	}
	return ip.Unmap().String(), nil
}

func validateIPRules(raw []string, maxCount int) ([]string, error) {
	if maxCount <= 0 {
		maxCount = 200
	}
	if len(raw) > maxCount {
		return nil, bad(fmt.Sprintf("最多 %d 条 IP 规则", maxCount))
	}
	rules := []string{}
	for _, entry := range raw {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		normalized, err := parseIPRule(entry)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(rules, normalized) {
			rules = append(rules, normalized)
		}
	}
	return rules, nil
}

func matchIPRules(addr netip.Addr, rules []string) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	for _, rule := range rules {
		rule = strings.TrimSpace(rule)
		if rule == "" {
			continue
		}
		if strings.Contains(rule, "/") {
			if prefix, err := netip.ParsePrefix(rule); err == nil && prefix.Bits() > 0 && prefix.Addr().Zone() == "" && !prefix.Addr().Is4In6() {
				if prefix.Contains(addr) {
					return true
				}
			}
			continue
		}
		if strings.Contains(rule, "-") {
			startStr, endStr, ok := strings.Cut(rule, "-")
			if !ok {
				continue
			}
			start, err1 := netip.ParseAddr(strings.TrimSpace(startStr))
			end, err2 := netip.ParseAddr(strings.TrimSpace(endStr))
			if err1 == nil && err2 == nil {
				start, end = start.Unmap(), end.Unmap()
				if start.Is4() && end.Is4() && addr.Is4() && addr.Compare(start) >= 0 && addr.Compare(end) <= 0 {
					return true
				}
			}
			continue
		}
		if ip, err := netip.ParseAddr(rule); err == nil && ip.Zone() == "" {
			if ip.Unmap() == addr {
				return true
			}
		}
	}
	return false
}
